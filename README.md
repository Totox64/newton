# Newton

Newton est un orchestrateur local qui fait développer des applications par des agents Claude Code.
Chaque demande (feature ou bug) est un ticket, que des agents spécialisés font avancer d'étape en étape.
Tu réponds à leurs questions et tu valides aux points d'arrêt.

Current state: base 4b, end of step 1. A ticket created in the Backlog moves on its own from the specification to the
merge: six agents (Analyste, Designer, Architecte, Développeur, Relecteur, Testeur) take it to the acceptance test,
then Newton pushes the branch, opens the pull request, follows the CI and leaves the merge to GitHub. The Éclaireur
writes the launch sheet of each project; each ticket has its own ports, and nothing an agent launches outlives it.

## Prérequis

- Go 1.27
- git
- le CLI `claude` (Claude Code)
- le CLI `gh` (GitHub), connecté au compte qui peut pousser sur les dépôts des projets (`gh auth status`)
- Linux
- Google Chrome (ou Chromium), pour la passe ergonomie de l'audit et les captures du Testeur
- pour donner Docker aux agents (facultatif) : Docker et `sudo apt install uidmap slirp4netns`, voir plus bas

## Lancer

```bash
make build
./bin/newton serve
```

Puis ouvrir <http://127.0.0.1:7777>. Newton n'écoute qu'en local.

| Option | Variable | Défaut |
|---|---|---|
| `--data` | `NEWTON_DATA` | `$XDG_DATA_HOME/newton`, sinon `~/.local/share/newton` |
| `--addr` | `NEWTON_ADDR` | `127.0.0.1:7777` |
| | `NEWTON_CLAUDE_BIN` | `claude` |
| | `NEWTON_GH_BIN` | `gh` |
| | `NEWTON_DOCKER_SOCK` | `$XDG_RUNTIME_DIR/newton-docker.sock`; with `--test`, no Docker |
| | `NEWTON_CHROME_BIN` | `google-chrome`, sinon `chromium` |
| `--test` | | instance de test, voir plus bas |

## Premier usage

1. Generate a subscription token in a terminal: `claude setup-token` (valid for one year).
2. In « Réglages », add the subscription with this token, then click « Tester ».
3. On the home page, add a project with the address of its repository. The Éclaireur writes its launch sheet.
4. Create a ticket. It starts on its own, unless you give it a parent ticket that is not finished yet.

## Ce que fait un ticket

| Étape | Agents | Ce qui t'est demandé |
|---|---|---|
| Spécification | Analyste, then Designer if the ticket touches the interface, then Architecte | With a design: validate the spec and the mockup, then the architecture. Without: validate the spec and the architecture together. At each stop you may ask for a change |
| Développement | Développeur | Rien |
| Revue | Relecteur | Rien |
| Recette | Testeur | Valider la recette, ou renvoyer au développement |
| Intégration | Newton, then GitHub | Nothing, unless an agent changed the CI configuration, or GitHub refused to merge the pull request by itself: you then merge it |
| Terminé | | La PR est fusionnée, la branche et le worktree sont supprimés |

**The stops of « Spécification ».** A ticket with a design stops twice, a ticket without one (a bug, or a feature that
does not touch the interface) only at the second kind of stop:

- **Mockup stop**, after the Designer (« Maquette à valider »): you validate the spec and the mockup together, and only
  then is the Architecte launched. You can have the spec or the design redone; there is no architecture to redo yet.
  Redoing the design keeps the spec. Redoing the spec erases the design: if the new spec still touches the interface,
  the Designer draws again and the ticket stops here again, else it goes on to the Architecte.
- **Architecture stop**, after the Architecte (« Architecture à valider », or « Spec à valider » without a design): the
  validation launches the Développeur. You can have the spec, the design (if any) or the architecture redone, with the
  parts that follow. With a design, redoing the spec or the design goes through the mockup stop again before the
  Architecte runs; redoing the architecture only runs the Architecte.

Autonomous mode skips both. A ticket that becomes autonomous while waiting at a stop goes on by itself.

- **Questions**: an agent in doubt asks, and the ticket waits for you. It can ask several independent questions at once:
  you answer all of them in a single submission, and the agent resumes once, with every answer. A question which depends
  on another answer is asked afterwards.
- **Mockups**: the Designer runs with Opus. Before drawing, it looks for the project's brand guidelines (colors, fonts,
  logos, layout rules) and applies them if there are any, on top of the existing components. It writes `maquette.html`
  in the ticket's pieces, then reads it again in Chrome as Newton will show it: in an isolated frame which runs its
  scripts, at a desktop width and at a phone width, including the screens which only a click shows. It fixes what is
  broken and reads it once more; when this review is impossible, it delivers the mockup anyway and says in one line that
  it was not reviewed, and why. Then it publishes the file on claude.ai with the Artifact tool, which no other agent
  has. The published page is private by default, but the content of the mockup does leave the machine. Publishing depends on what the
  claude.ai account of the subscription allows: when it fails, the Designer says so in one line and `maquette.html` stays
  available. Newton shows the local file and keeps no claude.ai address.
- **Design skill**: the Designer of every project works with the `frontend-design` skill, followed from GitHub; nothing
  to install, in your Claude configuration or in the project. Newton installs it with `claude plugin` from Anthropic's
  official marketplace (`frontend-design@claude-plugins-official`, repository `anthropics/claude-plugins-official`), in a
  configuration folder of its own, and checks it at startup then every 2 hours. `claude plugin update` only follows the
  version number of the plugin: a new text is taken when that number changes, and serves the briefs written after that
  check. Newton writes the text into the Designer's brief; no other agent receives it, and agents still load no personal
  skill or plugin.
  - *Priority*: when the project has a style or brand guidelines, its colors, fonts and components prevail, and the
    skill only applies to what they leave free (layout, hierarchy, interface texts, empty and error states,
    self-critique). It may depart from them only when the spec of the ticket explicitly asks for a visual redesign. With
    neither style nor guidelines, the skill guides the visual direction. The Designer's own rules (one self-contained
    `maquette.html`, isolated frame, review at both widths) always prevail.
  - *When it cannot be fetched* (GitHub unreachable, marketplace or plugin moved): the ticket goes on and no question is
    asked. The Designer uses the last version fetched and says in one line that the skill was not up to date; with no
    version at all, it draws without the skill and says it was not available. The next check comes 2 hours later, or at
    the next start of Newton. A Designer started while the very first installation is running draws without it.
  - A **resumed session** (after a question or a quota stop) keeps the skill it received when it started.
- **Long architecture**: the Architect returns the number of steps of the architecture. Up to 7 steps, the first
  realisation is given to one Développeur run. From 8 steps, it takes several runs, one after the other: as few as
  possible, each with a group of 4 consecutive steps at most, the groups being as equal as possible, the largest first
  (10 steps give 4, 3 and 3).
  - **Context limit**: when the context of such a run goes over **150,000 tokens** (what the model read on its last
    turn: input, cache read and cache created) while at least 2 steps of the architecture were left at its start, Newton
    tells the Développeur once, next to the result of its next Bash command. It then finishes the current step (commit,
    tests and lint green), starts no other one and returns the number of the last step done. Nothing is interrupted, and
    a run always does at least one step. Past the last step of the architecture, nothing changes. The threshold is fixed.
  - **Resuming**: the next run starts at the following step, even if the planned group was not finished. The steps left
    are shared again by the rule above; under 8 steps, one run gets all of them, without the limit of 4, and may be
    stopped in the same way. A result without that number counts every step asked as done; a number outside the steps
    asked fails the run.
  - Each of these runs starts from a new session and is told which steps are its own and which are already done. They
    are neither returns nor restarts, write one single pass of the « Développement » part, and the Reviewer runs once,
    after the last step. Each waits its turn like any other launch, and a failed run is restarted on the same steps. The
    « Fichiers de CI modifiés » stop is only checked after the last step.
  - Corrections (after the Reviewer or the Tester, a CI failure, a conflict, a discussion thread of the pull request, or
    a ticket you send back) always take one run, whatever its context. A ticket keeps one run, without any warning, when
    the number of steps is unknown (ticket whose architecture was written before this feature). No other agent has a
    context limit.
- **Memory**: agents are launched without Claude Code's auto memory, so the ticket sheet is their only memory from one
  ticket to another. The project's `CLAUDE.md` is still read.
- **Defects outside the ticket**: the agents which write a part of the sheet report apart every defect they notice
  outside the ticket and leave unfixed, with a short title and a description. The sheet lists them in a « Défauts hors
  de ce ticket » block, on every tab and also once the ticket is finished. Each one shows its title, its description,
  the part which reported it (and the pass, when the part has several); the defects of a pass stay when the part is
  rewritten. The block has an orange edge while a defect is left to decide, and its heading counts them (« sans
  ticket », « traité ici », « écarté »). A ticket with no reported defect has no block, and nothing is extracted from
  the text of the parts.
  - **Already reported**: before reporting a defect, the agent also reads the defects the current ticket already
    reported, whatever their state (set aside, treated here, with a ticket or not), which Newton writes for each run,
    and does not report one of them again. In doubt that it is the same one, it reports its own. Newton compares
    nothing itself.
  - **Existing ticket**: before reporting a defect, the agent reads the list of the other tickets of the project from
    Backlog to Intégration (Auditeur proposals, paused tickets and tickets waiting for their parent included; neither
    finished nor cancelled ones), which Newton writes for each run. If one is about the same subject, the defect is still
    reported and the sheet shows « Ticket existant » (number, title, link, step and state). It is not counted as left
    without ticket and has no button to create one. If the match is wrong, **« Pas le même sujet »** removes it in one
    click. The defect stays attached to a ticket which finishes later; if that ticket is cancelled, it is shown as
    « annulé » and the buttons come back.
  - **« Créer un ticket »** opens the « Nouveau ticket » window on the sheet, filled with the title and the description
    of the defect and the type « Bug ». Every field stays editable, and nothing is created before « Créer le ticket ».
    The sheet then shows the created ticket (number, title, link, state) instead of the button; if that ticket is
    cancelled, it is shown as « annulé » and the button comes back. The new ticket names its « Ticket d'origine » under
    its heading, without link once that one is cancelled. This is not a parent: the new ticket does not wait for it.
  - **Several tickets in one go**: from two defects left to decide (those which offer « Créer un ticket »), each of them
    has a checkbox, and a row at the bottom of the list holds « Tout choisir » and the button which creates the tickets
    of the chosen defects and says how many. The row stays at the bottom of the window while the list is on screen.
    Nothing is chosen in advance, and the button is inactive while nothing is. Each ticket gets what the window would
    propose: type « Bug », title and description of the defect as they are, the autonomous mode of the project, no
    parent, no « PRIO », no attachment; it names its « Ticket d'origine ». Tickets are created in the order of the
    block. To change a text or an option first, use « Créer un ticket », which stays on each defect.
    - A defect which got a decision between the display of the page and the sending (set aside, treated here, ticket
      already created, from another tab for instance) gives no ticket; the others of the batch are still created. The
      same batch sent twice creates nothing the second time.
    - The top of the block then says which tickets were created (number, title, link) and, for each defect left out,
      why. The live update keeps this result; it is gone once you change tab or page (a reload keeps it).
  - **« Traiter ici »** has the defect fixed in the ticket which reported it, from Backlog to Recette. The choice cannot
    be undone and interrupts no running agent. The defect is marked « à traiter dans ce ticket », then « traité dans ce
    ticket » once a Developer run has received it. Spec, design and architecture are not redone.
    - Before the first Developer run (Backlog, Spec), the Developer gets the defect along with the spec, with no extra
      run. All the defects waiting at that moment go to the same run, along with any other return.
    - Later, the ticket goes back to the Developer once the running agent is done, whatever its verdict, then through
      the review and the acceptance test again. At the validation of the acceptance test, or in Revue or Recette while
      the agent still waits in the queue, it goes back at once.
    - When the click would send the ticket back at once (the two cases above, on a ticket which is not paused), it is
      confirmed on the spot: « Traiter ici » unfolds a reminder of the effect and a « Renvoyer au développement »
      button, and nothing is sent before it. Each defect has its own confirmation. Everywhere else a single click is
      enough. If the sheet offered a single click but the ticket has since moved to one of these cases, nothing is
      changed: the sheet comes back with the confirmation open and says why.
    - On a ticket that is paused, stopped, waiting for an answer or for the CI changes to be allowed, nothing moves
      until it starts again.
    - A ticket never enters « Intégration » while a defect is waiting, autonomous mode included. The Reviewer and the
      Tester are told the defect is part of the ticket and check its fix. A return it causes is counted as a user return.
    - A click which arrives too late (ticket in Intégration, finished or cancelled, defect set aside or with a ticket)
      changes nothing and shows why.
  - **« Écarter »** sets aside, in one click, a defect you will not turn into a ticket (a duplicate, for instance). It
    stays in the block, folded and marked « écarté », and no longer counts as left to do; « Rétablir » puts it back as
    it was. A defect with a ticket that is not cancelled cannot be set aside.
  - **In « À traiter »**: the detail of a spec, of a mockup, of an architecture or of an acceptance report to approve shows, above the validation, the
    defects of the ticket still to decide (« Défauts hors de ce ticket »), and only those. Each one offers « Créer un
    ticket », « Traiter ici » and « Écarter », with the effects described above; the page then comes back to the same
    item, or shows the first remaining one when « Traiter ici » sends the ticket back to the Developer at once. The
    confirmation described above applies here too: if the page offered a single click but the ticket has since started
    again, it comes back to the same item with the confirmation open, or, once the ticket has left « À traiter », asks to
    open its sheet. A refusal is shown in « À traiter ». For an acceptance report, the block also says that « Traiter ici » will not be
    possible after the approval. « Rétablir », « Pas le même sujet » and the creation of several tickets in one go stay on the sheet. Approving stays possible
    without deciding: the defects remain to decide on the sheet. The list and its counter do not change.
  - Each report is independent: Newton does not match two reports of the same defect, and agents are not told which
    defects were already reported or set aside.
- **Parent ticket**: the « Nouveau ticket » window has an optional « Ticket parent (facultatif) » list with every ticket
  of the project between Backlog and Intégration. The parent is chosen at creation, and can be changed with « Modifier la demande » while the child is still in the
  Backlog. While the parent is not in
  « Terminé », the child stays in the Backlog: no agent, no branch, no agent slot, even after « Passer en premier ». Its
  card says « attend le parent #n » and its sheet links to the parent. Once the parent is merged (by GitHub, by hand, or by Newton for a local remote),
  or cancelled, the child starts on its own, from the main branch, under the usual rules (a paused child stays paused).
  One ticket can be the parent of several, and a child can itself be a parent.
- **PRIO tag**: for a blocking ticket that has to be merged fast. Tick « Ticket prioritaire » in the « Nouveau ticket »
  window, or use the « PRIO » switch on the ticket sheet at any time before « Terminé »; the same switch removes it.
  Several tickets can be PRIO, in one or several projects. A « PRIO » mark shows on the Kanban card, on the sheet and in
  the command queue.
  - **Agents**: a PRIO ticket starts before every other ticket, the Éclaireurs and the pending audit pass, and it starts
    even when the agent limit is reached. Its agent counts: nothing else starts until the number of agents is back under
    the limit. Between PRIO tickets, the usual order applies.
  - **Commands**: its commands rank before all others. One that does not fit in the free points holds every weighted
    command of non PRIO tickets at once, without waiting 10 minutes. Setting or removing the tag applies to the commands
    already waiting.
  - **What it does not change**: nothing that runs is stopped or paused; the 10 points are not exceeded for it; the
    machine cap, the subscriptions (quota, expired token, weight 0, scarcity), the validations and questions, a pause, a
    parent ticket, launches suspended for an update (see « Suspended launches »), the integration step (CI and merge) and the order of the Kanban column stay as they are. It is never
    set by an agent.
- **Mode autonome**: set per project and per ticket, at any time. It skips every validation (mockup, architecture or
  spec, acceptance test), never the questions.
- **Early conflict check**: before a review and before an acceptance test, Newton updates the clone and checks with git
  alone that the ticket's branch still merges with the main branch. The check launches no agent, takes no place in the
  agent limit and leaves the worktree and the branch untouched. A result without conflict holds for 5 minutes: a ticket
  that waits longer (pause, quota, no free slot) is checked again. On a conflict, the agent does not start: the ticket
  goes back to the Developer, who merges the main branch into the branch (no rebase), resolves the conflicts and commits.
  - Before the review, the normal review and acceptance test then run on the result, with no extra review.
  - Before the acceptance test, the Reviewer comes back first and reviews the resolution only (see « Review after a
    fix »), then the Tester runs.
  No number of conflicts stops the ticket. If the check itself fails (fetch or git error), the agent starts anyway and
  the error goes to the technical journal. Nothing is checked while a CI failure, a conflict found at integration or a
  discussion thread is being fixed, nor when a run already started is taken up again (answer, restart, resume).
- **Review after a fix**: Newton records the branch commit covered by each review pass. When the Reviewer runs again
  after a return from the Reviewer or the Tester, it first checks that each blocking remark of the previous pass, or
  each failure of the recette, is fixed, then reviews only the branch's own changes since that commit (what comes from
  merging the main branch is left out), reading the rest of the code if the fix touches it. The same limit applies after
  a conflict found before the acceptance test: the Reviewer first checks that the conflict is resolved. The verdict
  still covers the whole work, and the list of modified or deleted existing tests still covers the whole ticket. The review covers
  the whole diff again if that commit is no longer in the branch (rebase), if the spec, design or architecture changed
  since, after a return you decided (recette, CI files, no commit), or when no commit was recorded (ticket already in
  progress at update time). CI, conflict and discussion fixes keep their own limited review.
- **Recette after a fix**: Newton records the branch commit covered by each recette pass. When the Tester runs again
  after its own return, it checks again each failed criterion, then each criterion the fix can touch according to the
  diff since that commit (what comes from merging the main branch is included, since the tested application contains
  it), and any criterion it has a doubt about. For each criterion not checked again, the recette cites the pass which
  actually proved it and says why the fix does not touch it. The verdict still covers every criterion. The first
  recette is unchanged, and every criterion is checked again if that commit is no longer in the branch (rebase), if the
  spec, design or architecture changed since, after a return you decided (recette, CI files, no commit), or when no
  commit was recorded (ticket already in progress at update time).
- **Limits**: a number of agents at the same time, set in « Réglages » (5 by default, from 1 to 20; tickets,
  Éclaireurs and Auditeur, all projects together); apart from it, a capacity of 10 points reserved for commands (0 to 5
  points per command, see « Poids des commandes et rejeu », none for an agent).
- **No limit on returns**: nothing stops a ticket because it comes back to the Développeur again and again (Relecteur,
  Testeur, red CI, conflict, discussion thread, review summary, general comment). Such a ticket can loop without end and use up tokens, for instance
  facing a bot which answers every reply of Newton: only « Mettre en pause » and « Annuler le ticket » stop it.
  Une commande qui ne tient pas dans les points libres attend son tour dans le hook, sans que l'agent le
  voie. The queue follows a priority order (PRIO tickets, Scouts, ticket closest to the end, projects in turn, then the order of the
  cards in their Kanban column; bug or feature makes no difference), but a command that fits in the free points
  overtakes those that do not. After 10 minutes of waiting, a command is protected: no weighted command ranked behind
  it passes before it, so free points build up until it fits. Higher-priority commands may still pass first if they fit
  in the free points. Waiting time does not
  count in the measured duration of a command, and an agent run has no maximum duration. The hook timeout is 24 hours,
  and a command that would wait that long is forced through. A command keeps its points until the end of its shell,
  even beyond 10 minutes: Newton raises the Bash tool timeout of the CLI to 2 hours, so that no command is moved to the
  background. The « Projets » page shows the points and the queue.
- **Longest command**: a command still running 60 minutes after its start is stopped, with the processes it started.
  Its points come back and the agent is told on the error output of the command. The time spent in the queue does not
  count, and the `timeout` asked by the agent does not shorten this duration. Without a machine cap, a process detached
  with `setsid` may survive until the end of the run.
- **Processes left behind**: what a command leaves running once its shell has ended (a server or tests started with
  `&`) holds points for what it uses. The command keeps its points until the first reading, 5 seconds later; then, at
  every reading, the points follow the highest of the RAM held now (file cache left out) and the average CPU since the
  previous reading, as a part of the machine share: 0 point up to 5 %, the usual 1 to 5 points beyond. Newton stops
  nothing when this goes over the 10 points: the next commands wait. The points come back when the processes end or the
  run ends. Those holding at least 1 point are listed with the running commands on the « Projets » page, marked
  « laissée en arrière-plan ». Without a machine cap nothing can be read: they hold 0 point. Docker containers are not
  counted.
- **Queue never blocked**:
  - when no foreground command holds points and processes left behind keep the queue from moving, the first weighted
    command of the queue passes anyway, one at a time: the 10 points may then be exceeded;
  - une commande admise qui n'a pas démarré au bout de 30 s (refusée par le CLI, par exemple) rend ses points ; si
    elle démarre plus tard, elle est recomptée ;
  - une commande qui ne fait qu'arrêter des processus (`kill`, `pkill`, `killall`, avec au plus des commandes déjà
    sans poids comme `echo` ou `ls`) passe aussitôt, même file pleine. Une commande mixte, comme
    « `pkill … ; timeout 50 python3 …` », garde un poids et attend son tour.

  If commands are waiting and none has passed for 10 minutes, the top bar says so on every screen (« file bloquée »)
  and the « Projets » page shows a warning with the commands that hold points. Rien n'est ajouté dans « À traiter ».
- **`sleep`**: waiting uses almost nothing, so it holds no points. A Bash call that only runs `sleep` (`sleep 60`,
  `sleep 1m 30s`, comments aside) passes at once, even when the queue is full. A call that runs `sleep` and anything
  else, waiting loops included (`until …; do sleep 1; done`), is not executed: it is sent back to the agent, which is
  told to redo it in several calls with the `sleep` alone in its own (see « Mesure des commandes des agents »).
- **Prompt cache**: Newton sets the cache duration of every agent but the Éclaireur. The Analyste, Designer,
  Architecte, Relecteur and Auditeur get 5 minutes, the Développeur and Testeur one hour. Writing a 5 minute cache is
  cheaper (1.25 times the input price instead of 2), but the Développeur and Testeur often run commands longer than
  5 minutes: the cache would expire and the whole context would be written again. The duration is fixed, a
  `CLAUDE_CODE_PROMPT_CACHE_TTL` inherited from Newton's environment is ignored, and only the Éclaireur keeps the CLI
  default.
- **Targeted tests only**: the Relecteur, Architecte and Analyste are told not to run the full test suite, the lint or
  the build of the whole project: the Développeur runs them and shows their output, and the CI runs them again. They
  only run the targeted tests they need to settle a precise point; the Analyste may run whatever it takes to reproduce
  a bug. When the output of the tests is missing from the part of the Développeur, the Relecteur returns a blocking
  remark instead of running the suite. This is an instruction, not a block: Newton does not filter these commands.
- **Failure**: a failed run is retried once. On the second failure, the ticket stops and waits for you to retry it.
- **Quota atteint** : plus rien ne démarre jusqu'à la réinitialisation, puis tout reprend seul.
- **Arrêt de Newton** (Ctrl+C, fermeture du terminal) : les agents en cours sont arrêtés, et leurs tickets repartent au redémarrage.
  Après un arrêt brutal, les agents restés seuls sont arrêtés au démarrage suivant.
- **Une seule instance** par dossier de données : une seconde refuse de démarrer.

### Propositions (projet Newton seulement)

The Kanban of the Newton project has a « Propositions » column, before the Backlog. A proposal waits there for your
decision: it never starts on its own and counts neither in the tickets in progress nor in the agent slots. From the
Kanban, the sheet or « À traiter », you **accept** it (it enters the Backlog, last) or **reject** it with a mandatory
reason. A rejected proposal is archived with its reason and date, never deleted. It has neither pause nor cancellation;
« Passer en premier » puts it at the top of the column, and the autonomous mode and the PRIO tag only take effect once
it is accepted. Proposals come from the Auditor.

### L'audit (projet Newton seulement)

The **Auditeur** (Opus) looks at Newton itself, from its measures and its interface, and files proposals. It runs at project
level, without a ticket, in a temporary working directory on the main branch, removed afterwards. An audit always plays its
four passes, each a separate run, in this order: **fiabilité**, **usage**, **tokens**, **ergonomie**, then a fifth step, the
**selection**. A pass has no limit on what it finds: each subject is a *candidate*, and nothing appears in « Propositions »
before the selection ends.

- **Ergonomie.** The Auditor browses the interface in a headless browser and attaches a screenshot to each proposal; it
  is shown under « À traiter » and on the ticket sheet, and the agents of the ticket read it. It does not browse the
  running instance but an **isolated copy**, which Newton builds when the pass starts and serves itself on a port of the
  run: no agent, no integration, neither `gh` nor `git push`, and a banner saying so. The copy shows the real projects,
  tickets, measures and proposals, **titles and descriptions included** (the screenshots may contain them, they stay on
  your machine); it holds no token (tokens are also masked in the texts of the measured commands), no CLI folder, no
  launch sheet and no answer to a question. It is removed at the end of the pass (`<données>/audit/`), or at the next
  start after a crash. The browser is the installed Chrome, driven by `newton navigateur` (`newton navigateur --aide`),
  without Node or any download. Without Chrome, the pass fails and says so.

- **Selection.** After the fourth pass, the Auditeur chooses among the candidates of this audit and those in reserve: at most
  5 proposals are created per audit, the most interesting first. A proposal keeps the audit and the pass that found it, and
  an ergonomics one keeps its screenshot, even after several audits in reserve. The selection first checks that each reserved
  candidate is still relevant (with an isolated copy when the reserve holds an ergonomics one), and discards those that are
  not, duplicates, and subjects already rejected, pending or open. A title identical to a rejected proposal (case and
  surrounding spaces ignored) is never created. Without any candidate, new or reserved, the audit ends without a selection
  (« Rien à proposer. »).
- **Reserve.** Every relevant candidate that is not selected is kept for the next selection, without limit of number or age.
  The reserve is invisible: the « Audit » block only gives counts (created, kept, discarded), and only a selection takes
  candidates out of it, either the one that ends an audit or a selection alone.
- **Lancement.** The « Lancer un audit » button of the project page works even if the board is not empty; it is disabled
  while an audit or a selection alone is running, waiting or stopped.
- **Selection alone.** Next to it, « Nouvelle sélection dans la réserve » runs the selection on the reserve only: one run of
  the Auditeur, no pass and no new candidate. It follows the rules of the selection above (5 proposals at most, stale
  candidates discarded, the others kept). The button is disabled while the reserve is empty, and while an audit or a selection
  alone is running, waiting or stopped. The « Audit » block then shows « Sélection seule » and its single step.
- **Automatique.** At most one audit a week: at the earliest 7 days after the end (or abandonment) of the last full audit,
  automatic or on demand, and only when no non-archived ticket of the project is between Backlog and Intégration (paused ones
  included, proposals excluded). A selection alone does not count for this delay, but no automatic audit starts while one is
  open. If there has never been an audit, it starts as soon as the board is empty.
- **Usual rules.** Subscriptions, quota, points, machine cap; a quota cut or a stop of Newton is not a failure. A failed pass
  or selection is retried once; on the second failure the audit stops and « À traiter » offers « Relancer » (from the failed
  step, without replaying the successful passes) or « Abandonner ». An abandoned audit creates no proposal: the candidates of
  its successful passes join the reserve. A selection alone follows the same rules; abandoning it creates no proposal and
  leaves the reserve intact.

**Comment Newton reconnaît son projet.** Le dépôt du projet est le même que l'`origin` du dossier source inscrit dans
l'exécutable par `make build`. Les écritures `git@hôte:chemin`, `https://` et `ssh://`, avec ou sans `.git` ou barre
finale, sans tenir compte de la casse, désignent le même dépôt. Sans dossier source (exécutable construit hors du
Makefile, dossier absent ou sans `origin`), aucun projet n'est reconnu.

### L'intégration

- Newton pushes the branch of the ticket, opens the pull request with `gh` and reads its state every 30 seconds.
  **It never merges a GitHub pull request itself.** As soon as the pull request is opened, and again after each pushed
  fix, it asks GitHub to merge it automatically once the conditions of the repository are met, with the merge method of
  the project (squash by default, or merge or rebase, set on the Kanban). Once the pull request is seen merged, by
  GitHub or by hand, the ticket goes to « Terminé » and the remote branch, the worktree and the local branch are
  removed, even if threads were left without a reply.
- **To set up on GitHub**, which Newton does not do: the « Allow auto-merge » option of the repository, and a protected
  branch with the conditions to wait for (required checks, reviews, resolved conversations). GitHub refuses the request
  when the option is off, and also, according to its documentation, when there is nothing to wait for.
- **Refused auto-merge**: the pull request stays open and the ticket stays in « Intégration », neither stopped nor
  restarted. The answer of GitHub is written to the ticket journal, and you merge the pull request by hand.
- **Waiting**: once the CI is over, the ticket waits for the merge without any time limit. The card and the sheet say
  what it waits for, with a link to the pull request: the CI (« CI en cours »), the merge by GitHub (« fusion par
  GitHub ») or a merge by hand (« à fusionner à la main »).
- **Auto-merge stays on while a fix is being made.** If the conditions are met in the meantime, GitHub merges without
  the fix; requiring resolved conversations on GitHub avoids it for threads. Pausing a ticket in Newton does not stop
  GitHub from merging either.
- **Discussion threads**: once the checks are over, an unresolved thread of the pull request, whoever wrote it, person
  or bot, sends the ticket back to the Developer with the whole thread (file, line, authors, the last 100 messages). The
  Reviewer then reviews the fix only, and the ticket goes back to integration without redoing the acceptance test. A
  resolved thread never sends it back.
- **Review summaries**: the general text of a review sends the ticket back too, once the checks are over, when the
  review comments or requests changes (not approved) and its text is not empty, whoever wrote it (person, bot or the
  account Newton uses). Every summary not handled yet and every thread to handle make a single return, and the Developer
  and the Reviewer read each summary in full, with its author. A summary is ignored when the review approves, is
  dismissed or still a draft, or when its author approved the pull request afterwards. Newton does not judge whether a
  summary asks for something: one with nothing to fix still costs a run of the Developer.
- **General comments**: a general comment of the pull request, outside any review, sends the ticket back under the same
  rules, whoever wrote it (person, bot or the account Newton uses), and is read in full, with its author and date. It is
  ignored when it is a reply of Newton, comes from `github-actions`, has no text, or when its author approved the pull
  request afterwards. Newton does not judge whether a comment asks for something: a « no new remark » from a bot still
  costs a run of the Developer. A comment already answered and then edited on GitHub does not send the ticket back.
- **Replies**: once the fix is pushed, Newton replies in each thread it gave to the Developer, with the text the
  Developer wrote for it: what was fixed, or why nothing changed (the reply is posted even without a new commit). It
  never resolves a thread. A thread whose last message is a reply of Newton does not send the ticket back; a later
  message does, including one you write with the account Newton uses. A message written after the thread was given to
  the Developer but before the reply does not. A failed reply follows the rule of integration failures (one retry, then
  the ticket stops), and no thread gets the same reply twice.
  A review summary and a general comment have no thread: the reply is a general comment of the pull request which names
  the review or the comment by its date and author, posted under the same rules and only once. That reply is how Newton
  knows it has been handled: deleting it on GitHub sends the ticket back again. Newton neither approves the pull request nor asks for a new review:
  when the Developer changes nothing, no push triggers one, and the pull request may still wait for an approval given by
  hand.
- **Public repositories**: the messages of anyone who can comment on the pull request reach agents which can run
  commands. Newton quotes them and presents them as external remarks, which reduces the risk without removing it.
- **Red CI: one rerun first.** When all checks are finished and at least one failed, for the first time on the head
  commit of the PR, Newton asks GitHub to run the failed checks again, and only them, without any agent. The sheet then
  says « CI relancée » until the outcome. Green, the PR waits for its merge as usual; still red, the ticket goes back to the
  Developer with the logs of this second failure. There is one rerun per commit, even after a restart of Newton.
  When the rerun is impossible (a failed check does not
  come from GitHub Actions, or GitHub refuses the request), the ticket goes back at once.
  Every rerun and its outcome are written to the technical journal, with the check names, to spot flaky tests.
- **Red CI or conflict**: the ticket goes back to the Developer with the logs of the failing checks (or the
  instruction to integrate the main branch), then the Reviewer reviews only the fix, then it goes back to CI, without
  redoing the acceptance test. No number of them stops the ticket. Newton waits for all checks to finish before sending
  back a red CI, and a red CI with threads, review summaries or general comments to handle makes a single return
  carrying both. For these
  fixes and those of discussions, the Developer and the Reviewer get a reduced brief: the whole spec, the last pass of the
  development and, for the Reviewer or after it returned the fix, of the review. The other parts and earlier passes are
  left out; the agent can still read the full sheet in `pieces/<ticket>/newton/fiche.md`.
  The Reviewer reviews these fixes with Sonnet, including after a return given during the fix, and does every other
  review with Opus.
- **Commit étranger** : si quelqu'un a poussé sur la branche du ticket, Newton ne l'écrase pas ; le ticket s'arrête
  avec un message.
- **Project without CI**: if no check appears 3 minutes after the pull request was opened, Newton considers the CI over,
  waits for the merge and marks the project « sans CI » until a check is seen.
- **CI pending for too long**: if the CI stays pending for more than 2 hours after the PR was opened or last updated,
  or after a rerun was asked or checks started again on a CI that was over (missing self-hosted runner, environment waiting for an approval), the ticket stops with a
  message, without automatic retry. « Relancer » opens a new delay of 2 hours.
- **Ticket sans commit** : il s'arrête à l'intégration, sans PR. « Relancer » reproduit le même arrêt ;
  « Renvoyer au développement » (avec un commentaire) le remet au Développeur, puis il suit le chemin normal.
- **PR fermée ou fusionnée à la main** sur GitHub : fusionnée, le ticket passe à « Terminé » ; fermée, il s'arrête,
  et « Relancer » ouvre une nouvelle PR.
- **Annulation** : elle répond tout de suite ; en tâche de fond, la PR est fermée, la branche distante et le
  worktree supprimés. La partie distante (PR, branche distante) ratée est retentée toutes les 10 minutes, 6 essais
  au plus ; Newton écrit alors un dernier message au journal et abandonne : la PR ou la branche distante restent
  peut-être sur GitHub, à supprimer à la main. Le worktree et la branche locale sont supprimés dans tous les cas.
- **Title of the merged commits**: the title of the pull request (`type(scope): description`), for the squash and merge
  methods.
- A local remote (a path or `file://`) is integrated without GitHub: Newton merges it itself, in a direct squash, without
  CI.

### Mise à jour vers le socle 4a

On the first start in base 4a, the tickets base 3/4 left at the « Intégration » step are pushed and opened as pull
requests, then follow the rules of « L'intégration ». The `gh` CLI must therefore be installed and logged in before
starting.

### Fiche de lancement, ports, et ce que Newton arrête

- **Éclaireur** (Haiku) : à l'ajout d'un projet, et pour chaque projet qui n'en a pas, il explore le dépôt et écrit
  la fiche de lancement : prérequis, démarrage, tests, vérification, et « À demander » pour ce qui manque (un secret,
  un accès). Il ne pose pas de question. La fiche est sur le Kanban, avec « Refaire la fiche ». Le Développeur et
  le Testeur la reçoivent ; le Testeur la corrige quand elle ne marche plus. L'Éclaireur compte dans la limite des agents.
- **Ports** : chaque ticket reçoit 10 ports entre 20000 et 29999, libres sur la machine et propres au ticket,
  donnés aux agents (`NEWTON_PORTS=20000-20009` et dans la consigne). Ils sont gardés jusqu'à la fin du ticket.
- **Nothing survives a run**: when an agent ends (success, failure or stop), Newton kills its process group, then
  every process carrying its marker (`NEWTON_RUN`), even detached (`setsid`, `nohup`), then every process whose
  `/tmp` is the agent's (a Chrome erases the marker and leaves the group), then removes the Docker containers and
  networks it created, and its temporary files.

### Temporary files of the agents

Each agent has **its own `/tmp`**: a directory on disk, `<data>/tmp/t<ticket>` (`<data>/tmp/p<run>` for the Scout and
the Auditor), mounted over `/tmp` for that agent alone. Everything it writes there goes in it: `mktemp`, Go builds,
test directories, Chrome profiles, paths written as `/tmp/…`. Its containers mounting a path under `/tmp` get the same
directory. Agents can read back with their file tools what they write in their `/tmp`, screenshots included.

- **Deleted** when the agent's work ends: success, failure, cancellation of the ticket.
- **Kept** when the same agent will resume its session: Newton stopped, quota reached, question asked. Its processes
  are stopped all the same.
- **At startup**, Newton stops what still runs on these `/tmp` (after a brutal stop) and deletes the directories that
  no run will resume. It never touches the `/tmp` of the machine, nor your Chrome.
- A deletion that fails changes nothing for the ticket: the error is logged, and the deletion is tried again at the
  next end or start.

**Limits**:

- An agent does not see the `/tmp` of the machine: a file to show it goes in the files of the ticket. A socket under
  `/tmp`, such as the one of an SSH agent, is out of its reach too.
- `sudo` and other setuid programs do not work for an agent.
- These files take disk space while the agents work.
- **No private `/tmp`** when the system refuses user namespaces, or when the data directory, the Claude CLI or Newton
  itself is under `/tmp` (this is the case of `make essai`): a warning is logged at startup, agents share the `/tmp` of
  the machine, and their temporary files are not deleted. That `/tmp` of the machine is not opened to their file tools.

### Part de machine : le plafond des agents

Les agents, tout ce qu'ils lancent (tests, builds, serveurs, processus détachés) et leurs conteneurs Docker partagent
**une part de la machine**, réglée dans Réglages › « Part de machine » : un pourcentage de CPU et un pourcentage de RAM,
de 10 à 90, **50 % et 50 % par défaut** (assez pour tes agents, leurs tests et leurs conteneurs, et il reste la moitié
de la machine pour ta session). Le CPU est une part de tous les cœurs (50 % de 8 cœurs = 4 cœurs pleins), la RAM une part
de la mémoire physique. Le plafond est **commun à tous les agents**, pas par agent, et le système le garantit : Newton
demande au systemd de ton utilisateur (cgroups v2) un groupe `newton-<empreinte>.slice` par instance, dont chaque
exécution reçoit un sous-groupe. Une commande qui dépasse la RAM est **tuée par le système** (jamais de swap) ; le CPU
est borné. Le serveur Newton reste hors du groupe : l'interface répond toujours.

- **Prise d'effet** : tout de suite, y compris pour les exécutions et conteneurs en cours, sans redémarrer Newton. Baisser
  la RAM sous ce que les agents utilisent déjà peut faire tuer des commandes en cours.
- **Arrêts forcés** : une exécution dont des processus ont été tués par le plafond mémoire montre un badge
  « mémoire ×N » dans le journal du ticket, qui survit au redémarrage. Si le CLI de l'agent lui-même est tué,
  l'exécution échoue avec « CLI tué : plafond mémoire atteint (RAM 50 % = 7,8 Go) » ; la règle d'échec habituelle
  s'applique (une relance, puis arrêt du ticket). Une exécution sans arrêt forcé n'affiche rien de plus.
  Seuls comptent les arrêts dus au plafond de cette instance, qu'ils touchent une commande, le CLI ou un conteneur.
  Un processus tué par le plafond propre d'une instance imbriquée (les tests de Newton en posent) n'est compté ni sur
  l'exécution ni au journal. Si les deux plafonds sont atteints dans le même instant (50 ms), un arrêt imbriqué peut
  être compté en trop.
- **The agent is told**: when the cap of this instance stops at least one process of a Bash command while the agent is
  waiting for it, the agent receives a notice in French next to the result of that command, whether the command failed,
  went on or ended with exit code 0, and even if its own shell was killed. It says that memory ran out, how many
  processes of the command the cap stopped, the peak RAM of the command (« inconnu » if it cannot be read) and the
  share of memory, as in « RAM 50 % = 8 Go », common to all agents, so the command did not necessarily exceed it by
  itself. It warns that the failure may come from the lack of memory rather than from the code, and advises to reduce
  the load instead of running the same command again. The output and the exit code of the command are not changed.
  There is no notice for a stop due to the cap of a nested instance, for a process left in the background (`&`) and
  stopped after its command has returned, for a Docker container, or without a cap. The agents of a nested instance run
  in their own groups: a stop of one of them is not told to the command that started that instance, even when the cap
  of this instance caused it.
- **Machine qui ne le permet pas** : sans systemd utilisateur, ou sans les contrôleurs `cpu` et `memory` délégués à ton
  utilisateur (cas d'une CI), Newton démarre quand même et lance les agents **sans plafond** ; les réglages le disent,
  avec la raison. Le réglage reste modifiable et enregistré. Une erreur de systemd sur une exécution est journalisée et
  affichée dans les réglages avec le numéro de l'exécution : le plafond n'est jamais ignoré en silence.
- **Plusieurs instances** : chaque dossier de données a son réglage et son groupe. Une instance lancée par un agent
  (la recette du Testeur) s'imbrique dans le groupe de l'exécution qui l'a lancée : elle ne fait pas sortir ses propres
  agents du plafond. The test instance (`--test`) has no Docker by default, so it does not touch the reserved Docker of
  the real instance, unless `NEWTON_DOCKER_SOCK` is set explicitly.
  Le groupe d'une instance disparue sans arrêt propre (instance de test tuée) est retiré au démarrage de l'instance
  suivante. Ne sont jamais touchés : le groupe d'une instance vivante, même au repos, un groupe qui contient encore des
  processus, ni un groupe hors de l'exécution qui englobe l'instance.
- **Limite** : un agent qui appelle lui-même `systemd-run --user` peut sortir du groupe. Seul un isolement par
  utilisateur ou par conteneur (voir plus bas) règle cela.

**Conteneurs.** Le proxy Docker de chaque exécution impose `CgroupParent` (et `cgroupparent` pour `docker build`) : le
conteneur est rangé dans le groupe de l'exécution, quoi que demande l'agent, donc sa mémoire et son CPU comptent dans
la part, et un conteneur qui dépasse la RAM est tué. Cela demande que le Docker réservé ait le pilote cgroup `systemd` en
cgroup v2, ce qui est le cas d'une installation par `scripts/docker-agents.sh` sous Debian 13. **Le service n'est pas
modifié par ce plafond : sur une machine où le Docker réservé est déjà installé, il n'y a rien à relancer.** Pour le
vérifier :

```bash
docker -H unix://$XDG_RUNTIME_DIR/newton-docker.sock info --format '{{.CgroupDriver}} {{.CgroupVersion}}'   # attendu : systemd 2
```

Si la réponse est autre (« cgroupfs 1 » par exemple), les réglages affichent « conteneurs non plafonnés » avec le pilote
trouvé, et Newton fonctionne en attendant. Pour y remédier, avec cgroup v2 : mets
`{"exec-opts": ["native.cgroupdriver=systemd"]}` dans `~/.config/newton-docker/daemon.json`, puis relance
`systemctl --user restart newton-docker`.

### Mesure des commandes des agents

Each Bash command of an agent is measured: duration, peak RAM, CPU time and stops forced by the cap. The measures are
saved with the original command, the run, the ticket and the project. They give the commands their weight, and they are
summed up in the « Mesures » tab of the interface and by `newton mesures` (see « Lecture des mesures par les agents »).
Its « Apprentissage des poids » tab shows whether the weights are right (see « Poids des commandes et rejeu »).

**Mechanism.** The settings passed to the agents declare a `PreToolUse` hook on the Bash tool, with a 900 s timeout
(`engine.HookTimeout`). The hook (`newton hook <socket>`) asks Newton for a token through a Unix socket of the instance
(`hook.sock`, in the sockets directory) and answers « allow » with the rewritten command: **a prefix is added in front of
the original command, on its first line, and the command itself stays intact**, so it runs in the same
shell, with the same working directory and environment. The added part (`newton start-cmd`) tells Newton, without
writing anything, that the command starts and which shell runs it. Newton then places that shell in a sub-group of the
capped group (the limits still apply) and reads, when the sub-group is empty (background included), `memory.peak`,
`cpu.stat` and `memory.events`. Newton is outside the group: the measure survives a command killed by a signal, by the
stop after 60 minutes or by the memory cap. Time spent in the hook is not counted. At the end of the shell, the points
of the queue come back, or follow what is left in the sub-group (see « Processes left behind »); the measure waits for
the empty sub-group.
When Newton has something to tell the agent (the context limit of « Long architecture »), the same answer also carries
it in `additionalContext`: the agent reads it next to the result of the command, which runs unchanged.

**After the command.** The settings also declare a hook on the `PostToolUse` and `PostToolUseFailure` events of the
Bash tool, with a 10 s timeout (`newton after-hook <socket>`). The CLI gives the same `tool_use_id` before and after a
command, which links the result to its token. The hook asks Newton whether it has something to tell about this
command, today only the memory notice (see « Part de machine »), and hands it to the CLI as `additionalContext`, which
the agent reads next to the result. Otherwise it writes nothing, also when Newton is unreachable; it never changes the
output of the command and always exits with code 0. An agent launched before an update of Newton keeps its settings, so
it gets no notice until its next run.

**Standard input.** A command preceded by Newton's prefix gets an empty standard input, unless it provides one itself
(heredoc, pipe, `< file`): reading it returns end of file at once instead of waiting for ever. This is not the case of
commands run without that prefix (Newton unreachable when the hook asks for the token, unknown run).

**Refused commands.** Before anything else, the hook may answer « deny » with a message in French instead: a command of
a known run that asks for `run_in_background`, or that mixes `sleep` and other commands, does not run, does not enter
the queue and leaves no measure. The message tells the agent to run it again in the foreground, or with `&` for a server
to leave running. The run goes on. For `sleep`, only what the command text shows is detected, including
subshells, substitutions, `sh -c`, `eval` and launchers such as `timeout` or `nohup`. A wait hidden in a script, a
`make` target or another language, or behind `xargs`, `find -exec`, `docker exec`, `ssh` or a heredoc fed to a shell
(`bash <<EOF`) is not seen, and a command with incomplete syntax is let through. Nothing is refused when Newton is
unreachable or does not know the run.

**Sans plafond posable** (pas de systemd utilisateur, ou contrôleurs non délégués, comme sur la CI) : la commande est
enregistrée avec sa durée seule ; pic de RAM, temps CPU et arrêts forcés sont « inconnus » (jamais zéro).

**Newton injoignable** (redémarrage pendant une exécution) : le hook rend la main au bout de 3 s au plus
(`measure.ReachTimeout`) sans rien écrire, la commande d'origine s'exécute, sans mesure. Une mesure n'est jamais
partielle : si Newton s'arrête ou si le groupe disparaît avant la fin de la commande, elle est abandonnée.

**Points and measure.** A command is measured once, when its group is empty, processes left behind included: one line,
with its total duration, its weight and its waiting time. The points followed after the end of its shell do not change
the recorded weight.

**Limites.**
- Un agent peut contourner la mesure (sortir du groupe, ou envoyer lui-même un faux `start-cmd`) : voir la limite du
  plafond ci-dessus.
- What an agent leaves behind is counted from readings: a server that suddenly starts working can take the machine
  over the 10 points until the next commands wait for it. Only the machine cap bounds what it uses.
- La dernière commande d'une exécution peut ne pas être mesurée si le CLI se termine aussitôt après elle : son groupe
  disparaît avec lui.
- Les conteneurs Docker lancés par une commande restent sous le plafond, mais leur consommation n'entre pas dans la
  mesure de la commande qui les a lancés. Les outils autres que Bash ne sont ni interceptés ni mesurés.
- Le faux CLI ne lance pas de hook : le hook et l'enrobage sont testés directement. Ce qui ne se vérifie qu'avec le vrai
  CLI est listé dans la recette du ticket.

**Voir une mesure sans le vrai CLI** (instance de test, `make essai`) : avec `FAKECLAUDE_SCRIPT_DIR` pointant un
dossier qui contient `analyste.sh`, le script lit le fichier de réglages dans `/proc/$PPID/cmdline` (`--settings`),
donne une entrée JSON `{"tool_name":"Bash","tool_input":{"command":"…"}}` à la commande du hook, puis exécute avec
`sh -c` le champ `hookSpecificOutput.updatedInput.command` de sa réponse. La mesure compte dans l'onglet « Mesures » (colonnes
CPU et RAM max).

### Idle wait warning

An agent can spend its whole run waiting for something that cannot happen in time, then fail at the maximal duration.
When a running agent has waited **20 minutes in a row** without activity, Newton reports it while the run is still
going: a « L'agent ne fait qu'attendre » box on the ticket sheet, saying for how long, and one « Attente sans
activité » event in the technical journal (« Mesures » page and `newton mesures journal`), with the duration and never
the text of a command. A run without a ticket (Éclaireur, Auditeur) only gets the event. The box stays until the run
ends; it then says whether the agent is still waiting or has resumed. Newton stops nothing and does not change the
ticket: you decide.

- An **idle command** is one the agent is waiting for, running for at least 1 minute, with less than 1 s of CPU time.
  Idle commands running together count once. A short cheap command (`date`, `curl`) does not reset the count.
- A command with at least 1 s of CPU time (tests, build) resets it.
- Not counted: the time spent in the command queue; a command the agent does not wait for (a
  server left behind a finished shell); a command whose CPU
  time cannot be read.

**Limits.** The CPU of Docker containers is not part of the command that started them: a long Docker build can be
reported wrongly. On a machine where no cap can be set (see above), there is no per-command CPU reading, hence no
warning at all.

### Poids des commandes et rejeu

A command weighs 0 to 5 points. A weight of 1 to 5 tells **how much RAM and CPU it takes while it runs**, not how long it
runs: the highest of its peak RAM and its average CPU, as a share of the machine share. A command heavy in RAM or CPU
weighs 5 whether it runs for one minute or two hours. A measure shorter than 1 s counts with its RAM only: several cores
busy for an instant do not make a command heavy. A long command that uses the CPU only in bursts has a low CPU average,
so its weight then comes mostly from its RAM peak.

A measure is **light** if it meets all three fixed thresholds, bounds included: duration ≤ 2 s, peak RAM ≤ 100 MB and
CPU time ≤ 1 s. A command whose latest usable measure is light, and so are 9 out of 10 of its last 10 usable measures
(all of them when it has fewer than 10), has a **learned weight of 0**: it passes at once, even when the 10 points are
taken, and holds none. It is still measured at each launch; as soon as these conditions stop being met, it weighs 1 to 5
again. A weight of 0 can also be estimated (see below); it is never the start weight. The commands that are never
weighed, such as `ls`, have 0 with the origin `aucune`. A measure whose peak RAM or CPU time is unknown is not usable.

The weight is **appris** (learned) from the measures of the same command, else **estimé** (estimated) from the closest
measured pieces of the same project, else the **départ** (start) weight 3. Only the measures of the project of the command
count, those recorded before this rule included.

**Estimate, piece by piece.** A command is cut into **pieces** at `&&`, `||`, `;`, `|`, a lone `&` and newlines, outside
quotes, comments aside. The text of a heredoc (`<<EOF`, `<<'EOF'`…) is never read: it makes no piece, and a command placed
after it is weighed. Pieces never weighed (`ls`, `echo`…) and repeated ones are dropped, as is a `sleep` next to another
piece. Each piece is estimated on its own, and the command takes the weight of its **heaviest** piece:

- a piece already measured, with the very same text, is estimated from its own last 10 measures only: the lowest weight
  which covers **70 %** of them, whatever the other pieces of its program;
- any other piece is compared with the measured pieces of the same **program** (the name of its first word, leading assignments
  aside), the last 2,000 of them;
- the resemblance comes from the words they share (letters, digits and `_`): a rarer word counts more, and a long past
  piece counts a little less;
- the **10** most alike are kept, the most recent at equal resemblance. The estimate is the lowest weight, from 0 to 5,
  which covers **70 %** of their total resemblance: a careful choice, which prefers a weight too high to one too low;
- a piece whose program was never measured is ignored. If all are, the command gets the start weight 3.

**What a measure teaches.** Newton measures the whole command, not each piece. A measure of weight 0 is given to every
piece. Any other goes to the single piece supposed the heaviest: its estimate at that moment, or 3 if its program was
never measured; on a tie, a piece never measured wins over a measured one, then the first one. The other pieces learn
nothing from it, so that a light piece chained with a heavy one stays light when it has light measures of its own.

Two limits follow. A text close to a light piece, but never measured itself (`make fmt -v` after `make fmt`), may still be
estimated heavy once the heavy piece has run several times. And when all the pieces of a heavy command are already known
as light, Newton cannot tell which one weighed: the first takes the measure, and with fewer than three light measures of
its own it is then estimated heavy.

`./bin/newton rejeu` compares two rules on the recorded commands. The « ancienne » (previous) column estimates a command
as a whole, from the commands of the same program and subcommand (`go` commands split by scope), takes nearly their
heaviest recent measure and never estimates 0. The « nouvelle » (current) column is the rule above. Both columns weigh each
command with the measures finished before it, and are judged against the same real weight (0 for a light measure, else the
band of the load, RAM only under 1 s), over the commands both rules weigh; a command that only the current rule weighs is
not compared. It gives weight origins, under-estimated (with those of real weight 4 or 5) and over-estimated commands,
commands under 1 s (duration and CPU time) weighing 3 or more, the number and percentage of right weights (« commandes
justes »), and the split of the recorded weights of 3. It reads the database of the instance (`--data dossier` for another
one) without changing it, works on a temporary copy without secrets and gives no command text. It can run while Newton is
serving.

**« Mesures » › « Apprentissage des poids »** (`/mesures/poids`) tells whether the learning works, over a period:
« Aujourd'hui », « 7 jours » (default), « 30 jours », « 90 jours » or « Tout ». A command counts by its start date.

- A **weighed command** was recorded with a counted weight of 1 to 5, or a learned or estimated weight of 0. Its **real weight** is 0
  if its measure is light, else the band (1 to 5) of its measured load, computed with the machine share set **today**:
  changing the share changes the figures of the past.
- It is **evaluable** (« évaluable ») if its load is known. It is then **right** (« juste ») if the counted weight equals
  the real one, **under-estimated** (« sous-estimée ») if it is lower, **over-estimated** (« surestimée ») if it is higher.
  Commands that are not evaluable are counted apart; without any evaluable command a percentage is « inconnu », not 0 %.

The tab shows the percentage of right commands; the right, under- and over-estimated ones (with the under-estimated of
real weight 4 or 5); the same figures by origin of the weight (learned, estimated, start, unknown for old measures) and
by project; how the percentage evolves, by day (7 and 30 days) or by week from Monday (90 days and all history); and the
most often misweighed actions, 50 per page. That last list is the only place of « Mesures » showing command texts
(normalized command), with subscription tokens masked. The tab only reads: no weight, measure or queue is changed.

### Lecture des mesures par les agents

`newton mesures <vue> [options]` donne à un agent, **en lecture seule**, les mesures de l'instance de Newton qui l'a lancé.
L'agent la tape telle quelle depuis son worktree : Newton met un lanceur `newton` en tête de son `PATH`, il n'a pas à
connaître le chemin d'installation. `newton mesures --aide` donne le mode d'emploi.

| Vue | Ce qu'elle rend |
|---|---|
| `journal` | nombre d'événements techniques par type, puis les événements (date, type, identifiants du projet, du ticket, de l'exécution et de l'abonnement) |
| `executions` | number of runs by state, then the runs: agent, model, state, verdict, duration, tokens (input, output, cache read, cache created), cost (possibly unknown or a minimum, see « Incomplete costs »), stops by the cap, questions (each one counts, even several asked at once), `cause` and `motif` of the launch (see « Why a run was launched ») |
| `commandes` | durée, pic de RAM, temps CPU, arrêts par le plafond, attente, poids des commandes et origine de ce poids (`appris`, `estimé`, `départ` ; `aucune` pour une commande non pesée) ; « inconnu » (`null` en JSON) reste distinct de zéro |
| `usage` | interface actions by screen, then by action, share of refused ones, and two average click counts: journey clicks (everything since the previous action) and screen clicks (since the last screen opening); rows with an unknown value are left out of each average and counted separately. Several tickets created in one go from a sheet count as one creation each, only one of which holds the clicks (the others are counted as unknown) |
| `tokens` | totals by `--par agent` (default), `etape`, `modele`, `projet`, `cause` or `motif`: runs, tokens, cache share, cost (with the number of incomplete costs), returns to the Développeur by origin, restarts |

Options : `--depuis` et `--jusqu-a` (date `AAAA-MM-JJ` ou RFC 3339 en UTC, ou durée en arrière comme `24h` ou `7j` ; début
compris, fin exclue ; **par défaut les 7 derniers jours**, rappelés dans la sortie), `--projet <id|courant>` (`courant` :
le projet de l'exécution qui appelle), `--agent <nom>` (pas pour `usage`), `--par` (vue `tokens`), `--limite N`
(**50 lignes de détail** par défaut ; la sortie donne le total et le nombre de lignes omises, les comptes et totaux portent
toujours sur toute la période) et `--json` (une ligne JSON compacte). « Par étape » désigne la partie de fiche de
l'agent (spec, design, architecture, développement, revue, recette) ; l'Éclaireur et l'Auditeur sont comptés « hors étape ». Part de
cache : cache lu sur (entrée + cache lu + cache créé). Une période sans donnée le dit et rend le code 0.

On the « Mesures » screen, the « Questions » column counts each question, while « Résultat » counts runs: « 2 avec
question » means that two runs ended by asking, whatever the number of questions.

**Why a run was launched.** Each run keeps two values, set when it starts and never changed afterwards: its **cause**,
the cycle of work it belongs to, and its **motive** (`motif`), what started it at that moment. `executions` shows them on
every line (`cause=…`, `motif=…`; `"cause"` and `"motif"` in JSON).

| `cause` | The run belongs to |
|---|---|
| `premiere` | the first realisation: everything launched on a ticket before a first return or change request |
| `relecteur` | the fix after a return of the Relecteur |
| `testeur` | the fix after a return of the Testeur |
| `ci` | the fix after a CI failure |
| `conflit` | the fix after a conflict with the main branch, found once the pull request is open |
| `discussion` | the fix after discussion threads, review summaries or general comments of the pull request, with or without a red CI |
| `conflit anticipé` | the integration of the main branch after a conflict found before the review or the acceptance test, and the review of the resolution before the latter |
| `utilisateur` | the fix after you sent the ticket back to the Développeur |
| `modification` | a part of the specification redone at your request at a stop of « Spécification » |
| `hors ticket` | a run without a ticket (Éclaireur, Auditeur) |
| `inconnue` | nothing known: run recorded before causes existed |

| `motif` | The run started |
|---|---|
| `normal` | because the ticket reached the agent in the ordinary course |
| `question` | after your answer to a question of the agent |
| `relance` | after a failure, by the automatic restart or by « Relancer » |
| `reprise` | after a quota, a stop of Newton, or a session resume refused by the CLI |
| `inconnu` | nothing known: run recorded before motives existed |

- A return of the Testeur, the CI, a conflict, a discussion or you opens a cycle of that cause. The run of the Développeur that follows
  carries it, and so do the review and the acceptance test of that fix, until the next cycle.
- A return of the Relecteur during the first realisation opens a `relecteur` cycle. On the review of a fix it opens none:
  a conflict fix refused by the Relecteur stays `conflit`.
- An early conflict opens no lasting cycle: the ticket gets back its earlier cause, when the Developer is done if the
  conflict was found before the review, at the verdict of the Relecteur on the resolution if it was found before the
  acceptance test.
- A change requested at a stop of « Spécification » (mockup or architecture) gives `modification` to the part redone and
  to the parts downstream redone after it. An architecture never written before, which is the case after a change asked
  at the mockup stop of a new ticket, is `premiere`. The Développeur launched once the architecture stop is validated is
  `premiere`.
- The motive never changes the cause.
- Nothing is estimated for the runs recorded before: they read `inconnue` and `inconnu`. A ticket already in progress at
  the update keeps the cause `inconnue` until an event sets one (return of the Testeur, the CI, a conflict, a discussion or you, change
  request, specification handed to the Développeur); a return of the Relecteur is not enough.

`tokens --par cause` groups runs, tokens and cost by cause, and `tokens --par motif` by motive; the groups add up to the
total. By cause, each return counts in the group of its origin (`conflit`, `conflit anticipé`, `ci`, `discussion`,
`utilisateur`, `relecteur`, `testeur`),
and an automatic restart in the cause of the run it is attached to. By motive, a return or a restart follows its run.
Without an attached run they count as « hors exécution ». The `relances` figure counts automatic restarts only, so it can
be lower than the number of runs with the motive `relance`, which also includes « Relancer ».

**Comparing before and after the split into several runs** (see « Long architecture »). For one ticket, add up
`cache_lu` and `cout_usd` over the Développeur runs (lines with `ticket=<id>`) of its first realisation, those before the first
Relecteur run of that ticket: list them with `newton mesures executions --agent developpeur`, and the Relecteur runs
with `--agent relecteur`, with `--depuis` and `--limite` large enough. Compare with the reference measured before the
split (17 to 24 December 2026), on average per ticket: **4.72 M tokens read from cache and 1.57 $**. This reference
covers the tickets whose PR has 8 commits or more.

**Comparing before and after the context limit** (see « Long architecture »). Reference measured before it (24 to 31
December 2026) on the Développeur runs of first realisations: **0.87 $ on average per run**, and **49 % of their cost in
the runs of 30 model turns or more**. To compare:
- `newton mesures tokens --agent developpeur --par cause`: in the group `premiere`, divide the cost by the number of
  runs;
- `newton mesures executions --agent developpeur`: cost, `cache_lu` and `cache_cree` of each run (keep the lines with
  `cause=premiere`), with `--depuis` and `--limite` large enough.

No view gives the number of model turns, so the 49 % cannot be measured again as such. The closest equivalent is the
share of the cost of the `premiere` runs held by those whose `cache_cree` reaches 150,000: 40.0 $ out of 76.3 $ before
the limit (24 to 30 December, finished runs).

**Incomplete costs.** A run cut before the CLI returns its result (Newton stopping, ticket canceled,
CLI killed or crashed) keeps the tokens of the messages received, for ticket and project runs alike. Its cost in dollars
is not estimated:

| Run | Journal and « Mesures » tab | `executions` |
|---|---|---|
| cut before any result: cost unknown | « inconnu » | `cout_usd=inconnu`, `"cout_usd": null` in JSON |
| cut after a result, during a later turn: cost is a minimum | « au moins 0,35 $ » | the amount in `cout_usd`, then `cout_minimum=oui`, `"cout_minimum": true` in JSON |

A total that includes such runs reads « au moins 3,42 $ (1 coût inconnu) », the number counting both kinds, or
« inconnu » when none of its runs has a known cost. In the `tokens` view, `couts_incomplets=N` (`"couts_incomplets": N`)
follows the cost of each group and of the total; `cout_usd` is `inconnu` (`null`) when every cost is unknown. A cost that
really is zero stays 0. Runs recorded before this distinction keep their values.

**Ce qu'elle ne donne jamais** : un token d'abonnement, un secret de fiche de lancement, un texte saisi (noms et titres :
projets, tickets et abonnements ne sont désignés que par leur identifiant), la cause d'un échec (`runs.error`), le message
d'un événement du journal, ni le texte d'une commande Bash. La passe « fiabilité » de l'Auditeur voit donc qu'il y a des
échecs et lesquels, pas leur cause. Chaque vue ne fait que des `SELECT` aux colonnes listées une à une ; la commande n'a
ni requête libre, ni chemin de base, et n'écrit rien (ni journal technique, ni usage). Un test pose un repère dans chaque
colonne de texte et vérifie qu'il n'apparaît dans aucune sortie.

**Quelle instance.** La commande passe par le socket de l'instance (`hook.sock`) : elle n'ouvre jamais la base. Elle envoie
le dernier élément de `NEWTON_RUN`, l'exécution la plus intérieure ; l'instance l'accepte seulement s'il désigne une
exécution qu'elle connaît (il commence par un jeton propre à l'instance). Une instance de test lancée pendant une recette
lit donc sa propre base, jamais celle de l'instance réelle, y compris quand elle a été lancée depuis un agent de celle-ci.
Hors d'un agent (terminal de l'utilisateur) la commande refuse : « se lance depuis un agent de Newton ».

**Newton injoignable** (arrêté, en redémarrage) : message sur la sortie d'erreur, rien sur la sortie standard, code 3, en
4 secondes au plus. Un appel n'attend jamais dans la file d'attente des commandes pesées (`newton mesures` est une commande
non pesée). Codes : 0 réussite, 1 erreur de lecture, 2 arguments invalides, 3 Newton injoignable ou appel refusé.

**Consigne.** Le texte court qui annonce la commande est `agents.MesuresHint()` (`internal/agents/defs/_mesures.md`). Seul
l'Auditeur le reçoit.

**Limite.** Un agent peut toujours lire `newton.db` par une commande Bash (voir « Ce qui protège Newton des agents ») : la
commande garantit seulement qu'elle ne donne pas ces données.

### Docker réservé aux agents

Les agents n'ont pas ton Docker. Ils ont un second démon Docker, sans droits administrateur, lancé par un service
systemd de ton utilisateur, avec son socket et ses données à lui (`~/.local/share/newton-docker`) :

```bash
sudo apt install uidmap slirp4netns   # une fois
scripts/docker-agents.sh install       # écrit et démarre le service newton-docker
scripts/docker-agents.sh status
scripts/docker-agents.sh uninstall     # --purge supprime aussi ses images
```

Le script ne touche ni à ton Docker, ni à ton contexte `docker`, ni à `~/.docker`. Chaque exécution d'agent reçoit
`DOCKER_HOST` vers un proxy qui lui est propre : il relaie vers le Docker réservé et note ce que l'agent crée, pour le
supprimer à la fin. Sans Docker réservé, l'agent reçoit une erreur, jamais ton Docker. Les réglages disent s'il répond.
When the daemon cannot be reached, the end of a run that created nothing reports nothing; if the run had created
something, the cleanup failure goes into the technical journal.

### Go build cache of the agents

The agents have their own Go build cache, `<data>/go-cache` (`~/.local/share/newton/go-cache` by default), readable by
you only. Each agent receives it in `GOCACHE`, even when Newton's environment already sets one, and Newton never touches
your personal cache (`~/.cache/go-build`). A test instance, which has its own data directory, has its own cache.

- **Limit**: 5 GB (5 × 1024³ bytes) for all the agents together. It is not a setting.
- **When it is reduced**: at the end of every agent run (success, failure or stop) and when Newton starts, in the
  background. The least recently used files go first. At 5 GB or less, this removes nothing.
- **The limit can be exceeded** during a run. While an agent is running, files used in the last 2 hours or so are kept,
  so that no build breaks: the cache may then stay above 5 GB until a later run ends, at the latest the last one.
- **An unused cache is removed**: once no file of it has been used for 24 hours and no agent is working, all its content
  goes, whatever its size. Go dates a file it uses at most once an hour, so this happens 25 hours after the newest date
  of the cache: while Newton runs, or when it starts if that time has passed. The next build starts from nothing and is
  slower.
- A reduction that fails is written in Newton's log and tried again at the end of the next run; a removal of the unused
  cache that fails is also tried again an hour later.

What the agents had put in your personal cache before this stays there: run `go clean -cache` yourself, once,
preferably while no agent is working. An agent that sets another `GOCACHE` in a command is not prevented from doing so,
and the build Newton runs to update itself still uses your cache.

### Files of closed tickets

A ticket is closed when it is done, cancelled, or a rejected proposal. Newton then removes its files in two steps, by
itself and for good:

| When | Removed | Kept |
|---|---|---|
| At once | The worktree of the ticket; the working folders the agents left in `pieces/<ticket>/` (browser profiles, binaries, copies of repositories, even with images in them); `pieces/<ticket>/newton/` | What follows |
| 7 days after | Everything left in `pieces/<ticket>/` (mockups, screenshots, logs, the files you attached, the capture of the Auditor) and the conversations of all the agents of the ticket, in `subs/` | The text of the sheet, the questions and answers, the journal, durations, tokens and costs, which are in the database |

- A ticket which is not closed (at work, paused, waiting for an answer or for the quota, stopped on an error) keeps
  everything.
- The 7 days start at the closing and are not changed by a restart. For a ticket closed before this version whose date
  is unknown (cancelled tickets, rejected proposals, some done ones), they start at the first start of this version.
- A removal waits until nothing runs on the ticket. It is made in the background, at the closing, when Newton starts and
  then every 30 minutes, without delaying the pages. A removal that fails is written in Newton's log and tried again at
  the next of these passes; the state of the ticket does not change.
- A link is removed, never what it leads to.
- The conversations of the audits and of the Scout belong to no ticket and are kept.

### Ce qui protège Newton des agents, et ce qui ne le protège pas

- Les outils de fichiers des agents (Read, Edit, Write, Glob, Grep) n'ont accès ni à `newton.db` (qui contient les
  tokens), ni à `subs/`, ni aux identifiants Docker : Newton passe à chaque agent des règles `permissions.deny`.
- **Limite** : un agent tourne sous ton compte. Par une commande Bash, il peut encore lire `newton.db`, appeler Newton
  sur 127.0.0.1 (par exemple autoriser lui-même ses fichiers de CI, `POST /tickets/{id}/autoriser-ci`), ou viser `/var/run/docker.sock` si tu es dans le groupe `docker`. Seul un isolement par utilisateur
  ou par conteneur règle cela ; c'est une étape à venir. Le bac à sable de Claude Code n'est pas utilisé : sous Linux,
  chaque commande y a son propre `localhost` (un Testeur ne joindrait plus le serveur qu'il vient de démarrer).

### Les deux interdits des agents

Newton contrôle le diff de chaque ticket, en plus des consignes données aux agents :

- **Fichiers de CI modifiés** (`.github/workflows/`, `.gitlab-ci.yml`, `Jenkinsfile`…) : le ticket s'arrête au point
  d'arrêt « Fichiers de CI modifiés », même en mode autonome. Tu autorises ces changements ou tu renvoies au
  développement. Une autorisation vaut pour ce contenu précis : une nouvelle modification redemande ton accord.
  Ce contrôle a lieu après le Développeur et juste avant de pousser.
- **Tests existants modifiés ou supprimés** : Newton en donne la liste au Relecteur, qui doit justifier chacun par la spec.
  Une revue qui n'en cite pas un est refusée.

## Les écrans

| Écran | Ce qu'on y fait |
|---|---|
| À traiter | Everything waiting for your decision, across all projects: questions from agents, specs, mockups, architectures and acceptance reports to approve, proposals to approve or reject, modified CI files to authorize, stopped tickets, stopped audit. The list on the left, the detail and the answer on the right. A ticket waiting for several questions is one item of the list and of its count (« 3 questions »): the detail shows them in one block, numbered, each with its own answer field, and a single button. Every answer is required, up to 10 000 characters; a refused submission records none of them, names the questions at fault and keeps the typed texts. At a stop of « Spécification », the parts are collapsible and what the stop validates is unfolded: at the mockup stop, the spec and the design with its mockups and files (no architecture); at the architecture stop of a ticket with a design, the architecture, the spec and the design being folded; without a design, the spec, the architecture being folded. The decision block says what is to be validated and what comes next, and its button says what it launches (« Valider et lancer l'Architecte » or « Valider et lancer le développement »); for an acceptance report, the Tester's verdict, the text and the screenshots, those the report cites first and the others in a folded block that gives their number (see « Images of a ticket »). Above each of these validations, the defects the ticket reported and you have not decided yet can be decided (see « Defects outside the ticket »). For a ticket, a link at the top (« À toi : valider la spec », for instance) leads to the block where you decide; below 760 px it sits above the list and names the ticket. It is the home page as soon as there is something to handle. |
| Projets | One line per project: the number of tickets at each step and what is running now. In the « Machine » block, each command fits on one line cut with « … »: a click unfolds it. A waiting command of a PRIO ticket carries the « PRIO » mark, and the agent count shows the real number, even above the limit. This is the home page when nothing waits for you. |
| Kanban d'un projet | One column per step (including « Propositions » on the Newton project), one card per ticket with its number (« #176 », first on the title line) and its state (« ? 3 questions » when several wait); a ticket waiting for its parent says « attend le parent #n », a card of « Intégration » with a pull request says what it waits for (« CI en cours », « fusion par GitHub » or « à fusionner à la main ») and links to the pull request, and a PRIO ticket carries the « PRIO » mark and a coloured left edge, without moving in its column. Cards can be dragged with the mouse to another place in their column: the order is saved, and at equal step the ticket placed higher goes first, bug or feature (a new ticket comes last). A card cannot be moved to another column, and the « Terminé » column cannot be reordered: it shows only the last 10 merged tickets, the most recent at the top, and its counter gives the total; with more than 10, a link at the bottom of the column (« Voir les 45 terminés », for instance) gives that total again and opens the list of finished tickets. Tickets are created there (with an optional parent ticket and the « Ticket prioritaire » box): the « Autonome » box of the « Nouveau ticket » dialog opens in the project's mode; left as is, the ticket follows the project, and changed, the ticket gets its own mode. That dialog opens with the cursor in « Titre », including when it reopens after a refusal, where the cursor goes to the end of the kept title. The launch sheet is read there, and the default autonomous mode and the merge method are set there. On the Newton project, an audit or a selection alone in the reserve (« Nouvelle sélection dans la réserve ») is started there and its state is read there. Under the board, the runs of the Éclaireur and those of the Auditeur are folded by default, each behind a summary line (number of runs, total duration, total cost). Unfolded, the Auditeur shows its latest audit first; the earlier audits are behind a second fold (« 4 audits précédents », for instance), the most recent first, and the total covers every run. The « sans CI » mark appears if no check was seen on the last pull request of the project. The board takes the full width of the window: from a window about 1600 px wide, all the columns fit without horizontal scrolling; below that, the board scrolls horizontally. After a decision taken on a sheet opened from one of its cards, a box at the bottom of the board says which one, on which ticket (number and title), with a « Voir la fiche » link. Creating a ticket also stays on the board, with the dialog closed: the same box says « Ticket créé », the number and title of the new ticket, with the same link. It goes away by itself after 8 seconds (the mouse or the focus on it holds it) and is not shown again when the board is reloaded or reopened. |
| Tickets terminés d'un projet | Every finished ticket of the project, without limit (neither cancelled tickets nor rejected proposals), opened from the bottom of the « Terminé » column. One line per ticket with its number, type, title (with the « PRIO » mark if it has it) and merge date, year included. The most recently merged comes first, so the first 10 lines are the cards of the column. Tickets merged before Newton recorded merge dates show « inconnue » and come after all the others, ordered by the date of their PR, then by highest number. A click anywhere on a line opens the sheet of the ticket; the project name at the top goes back to its board. |
| Fiche d'un ticket | The six parts as tabs. The questions of a waiting ticket are answered in the same block as in « À traiter », at the bottom of the page; with several, the status says how many (« 3 questions »). On the « Recette » tab, the screenshots the report cites come first and the others are in a folded block that gives their number (see « Images of a ticket »). Without a part in the address (`?partie=`), the sheet of a ticket waiting at a stop of « Spécification » opens on the part proper to it (« Design » at the mockup stop, « Architecture » at the architecture stop of a ticket with a design, « Spec » without one); otherwise it opens on the part of the current step if it is written, else on the last written part, else on the current step with « Demande d'origine » unfolded (it is folded otherwise; a Backlog ticket or a proposal shows no part and the unfolded request). While the part of the current step is empty, a line above the content says where the ticket stands: « Le Développeur travaille sur la partie Développement » when an agent works on it, « Revue : pas encore commencée » when the ticket is « en attente », else the part and the status of the header (« Spec : question »); it replaces the empty part message of that tab. The tab of the current step has a dashed frame, and « (étape en cours) » for screen readers, whether it is displayed or not. A ticket in « Intégration » or « Terminé » has no tab marked, and its sheet still opens on « Recette » when that part is written. The live update never changes the displayed part, nor unfolds or folds the request. A ticket which reported defects outside its scope lists them in « Défauts hors de ce ticket », between the request and the tabs, where a ticket is created from each one (or from several at once, as soon as two are left to decide), the defect is fixed in this ticket (« Traiter ici ») or set aside (« Écarter », « Rétablir »), and an existing ticket named by the agent is shown (« Pas le même sujet » removes it); a ticket created that way shows « Ticket d'origine » (see « Defects outside the ticket »). A ticket with a parent shows « Ticket parent » with a link and its state (no link once the parent is cancelled), and an « En attente du ticket parent » box while it waits. In « Intégration », once the CI is over or once GitHub has refused the auto-merge, a box says who has to merge the pull request (GitHub, or you, with the answer of GitHub) and links to it (see « L'intégration »); it is absent on a paused ticket and on a local remote. The « PRIO » switch (absent on a finished ticket, which keeps its mark), the « Autonome » switch, the journal, and the « ⋯ » menu (« Mettre en pause », « Passer en premier », cancel). A ticket whose agent only waits shows a « L'agent ne fait qu'attendre » box (see « Idle wait warning »). A paused ticket shows a « Ticket en pause » box with a « Reprendre » button: it does not move forward until resumed (a run still going finishes first). When a part is rewritten, the tab shows the latest pass, which only holds what changed since the previous one; older passes stay folded below, newest first, even for a part that has to be redone. When the ticket waits for your decision, a link under its status leads to the action block at the bottom of the page, whatever the tab; with nothing to decide, there is no link. When the sheet was opened from a card of the board, an accepted decision (validating, answering, restarting, asking for a change, sending back, allowing the CI changes, validating a proposal) goes back to that board; settings (pause, resume, « Passer en premier », « Autonome », « PRIO ») stay on the sheet, which keeps that origin across settings, refusals and tabs. Opened any other way (address, « Projets », « À traiter », the journal, a parent ticket link, the board's confirmation), the sheet reloads as before. A refused action stays on the sheet and keeps the typed text: its form comes back unfolded and filled, or, if the ticket no longer offers it, the text is shown under the error to be copied. A finished ticket has no « Autonome » switch, no « ⋯ » menu and no pause box, even if it was paused before; it keeps the journal and the link to its PR. While a ticket is in the Backlog, not cancelled and not being started (paused, waiting for its parent or after a failed start included; an accepted proposal too, but not one still in « Propositions »), « Modifier la demande » opens a window filled with its type, title, description, parent and attachments. It has the limits of « Nouveau ticket », applied to the pieces kept plus the new ones; each current piece can be removed, and the Auditeur's capture is not listed. The parent list leaves out the ticket itself and the tickets already waiting for it; the current parent stays, even done or cancelled. Saving is all or nothing; « PRIO », « Autonome », the pause and the place in the column do not change. A refusal opens the window again with the input (new files have to be chosen again), and closing it goes back to the current request. If the ticket started during the input, nothing is saved and the typed title and description stay readable at the top of the sheet. |
| Journal d'un ticket | Each run with its duration, tokens and cost, the totals, the technical events of the ticket (refused auto-merge, return for a discussion, CI rerun and so on, kept 90 days, oldest first), and the questions with their answers, one entry per question, even when several were asked at once. A run cut before its result shows its cost as « inconnu » or « au moins … » (see « Incomplete costs »). |
| Réglages (icône ⚙) | Les abonnements et leur quota, la part de machine (plafond CPU et RAM des agents), le nombre d'agents en même temps, l'état du Docker réservé, la version du CLI Claude et sa dernière vérification, la version de Newton en service et sa mise à jour. |

Every screen shows the same icon in the browser tab, a green apple served by Newton itself, on the test instance too.

**Mockups of a ticket.** Each HTML piece written by the agents is read inside the ticket, on the ticket page (Design
tab) as in « À traiter » (Design part of a spec), in a frame with its name and a link « Ouvrir dans sa propre page »
that opens it alone in a new tab. The scripts of an HTML page written by an agent run, in the frame as in its own page,
but isolated: they cannot read Newton nor act on it, and have no `localStorage` nor cookies; forms are not sent and
pop-ups are blocked. Two risks remain: such a script can send the content of its page over the Internet, or slow the tab
down if it loops. The scripts of every other piece (files you attached, the Auditor's capture, an SVG…) stay blocked.
The frame has a fixed height, scrolls inside and can be stretched with its corner. The live update leaves an unchanged
mockup as it is (scroll and height included) and reloads a rewritten one.

**Images of a ticket.** The images the user attached to a ticket are shown as thumbnails on its page, like the
agents' screenshots and the Auditor's capture; the other attached files stay links that open in a new tab. A click on
a thumbnail shows the image full window, without leaving the page, on the ticket page as in « À traiter ». Each block
of images (user attachments, screenshots, Auditor's capture) is browsed on its own: « Précédente » and « Suivante »,
or the left and right arrow keys, loop through it. « Fermer », Escape or a click outside the image closes the view.
While it is open, the page content is not updated. Ctrl, Cmd or Shift + click still opens the image in a new tab.

With an acceptance report, on the ticket page as in « À traiter », « Captures d'écran » shows first the screenshots the
report cites, then a folded block with the others, named after their number (« 34 autres captures », « 1 autre
capture »). It stays unfolded through the live updates, but not from one visit to the next. A screenshot is cited when
the text of the latest pass holds its exact name, case included and not as a piece of a longer name, or a name with
`*` that matches it (`critere-11-*.png`; `*` stands for any run of characters). A name with `*` is read when it is
the whole content of an inline code, or when it ends with the extension of an image and follows a space, a `/`, a
table bar or an opening or separating punctuation: the `*.png` ending `shot-{1,2}*.png` is not read on its own. Nor is
a bare `*.png` after a space inside a longer inline code. Other ways to name a group are not recognised, and
older passes do not count. When nothing is cited, every screenshot stays visible, without a folded block. The two
groups are two blocks for the full-window view: each is browsed and counted on its own.

In the text of a part (all six, older passes included, on the ticket page as in « À traiter »), a file name written
as inline code links to the piece of that name, when the agents' folder of the ticket holds it. The match is exact,
case included: a pattern such as `critere-3-*.png`, a code span holding anything besides the name, a user attachment
or the Auditor's capture stays plain text. A click on the name of an image shows that image alone in the full-window
view, without « Précédente » or « Suivante », and closing returns to the link; any other file opens in a new tab.

The top bar also carries a link named after the last project viewed (board, list of finished tickets, sheet or journal), which opens its Kanban from any screen. As long as no project has been viewed, it only appears if there is a single project.

On every screen the top bar also gives a short summary of the machine: the points used out of the capacity, and the
number of waiting commands when there are any (« Machine 8 sur 10 points · 2 en attente »). It says so in words, and
changes colour, when the capacity is exceeded (« capacité dépassée ») or the queue has stopped moving (« file
bloquée »). It follows the live update. A click opens the « Machine » block of the « Projets » screen, which gives
the detail.

The top bar also shows the consumption of every subscription, in the order of the « Réglages » table: its name and
the rate used in the « 5 heures » and « 7 jours » windows, on every screen, without hovering. A click on that frame,
or Tab then Enter, opens a detail with the next reset time of each window; Escape, or a click or focus elsewhere,
closes it. A window for which Newton has never received a reading is shown « inconnu », never 0 %. Once the reset
time of a window has passed with no reading since, the bar shows 0 % and the detail says the time has passed (Newton
does not see usage made outside it); « Réglages » may then still show the previous rate. The alerts (exhausted,
expired, expiring soon, scarce, close to the limit) stay in front of the consumption, and « ⚙ » opens « Réglages »
in one click.

Among these alerts, « close to the limit » applies to any subscription, whatever its rank (its last reading is
`allowed_warning`): the bar names it (« essai 2 : bientôt à la limite ») and the tooltip gives its rates; if several
are, the oldest is named. If another subscription is scarce, both are named (« essai 2 : rareté · essai : bientôt à la
limite ») and the tooltip describes the scarce one; if the scarce one is itself close to its limit, its name is written
once (« essai 2 : rareté · bientôt à la limite »). An exhausted, expired or soon expiring subscription takes precedence
over these two states.

Les pages se mettent à jour seules, environ toutes les 2 secondes, sans jamais écraser un texte en cours de saisie.
Les parties écrites par les agents sont du Markdown : Newton l'affiche sans exécuter de HTML ni charger d'image extérieure.

## Données

Tout est dans le dossier de données, lisible par toi seul :

| Chemin | Contenu |
|---|---|
| `newton.db` | Base SQLite : projets, tickets, fiches, exécutions, abonnements et leurs tokens |
| `subs/<id>/` | Claude configuration folder of each subscription, with the conversations of the agents: those of a ticket are removed 7 days after it closes, see « Files of closed tickets » |
| `repos/<projet>/` | Clone du dépôt, propre à Newton |
| `worktrees/<projet>/<ticket>/` | Worktree de chaque ticket (`eclaireur/` et `auditeur/` : temporaires) |
| `pieces/<ticket>/` | Mockups and screenshots of the ticket; `newton/fiche.md` is the full sheet given to the fixes of a CI failure or a conflict, `newton/defauts.md` lists the defects the ticket already reported. Partly removed when the ticket closes, entirely 7 days after: see « Files of closed tickets » |
| `tmp/` | The `/tmp` of each agent at work or waiting to resume: see « Temporary files of the agents » |
| `agent-settings.json` | Règles d'accès passées aux agents |
| `docker-config/` | Configuration Docker vide donnée aux agents |
| `go-cache/` | Go build cache of the agents, kept under 5 GB and removed after 24 hours without use: see « Go build cache of the agents » |
| `maj/` | Mise à jour de Newton : voir plus bas |
| `skills/` | The Designer's skill: `claude/` is the Claude configuration folder where it is installed (about 23 MB), `frontend-design.md` the last version fetched |

Newton écrit son journal (erreurs du moteur, échecs de `gh` ou de git) sur la sortie d'erreur.

## Mise à jour du CLI Claude

Newton tient à jour le CLI `claude` de la machine : il lance `claude update` à son démarrage puis toutes les 2 heures.
C'est toujours actif, sans réglage ni interrupteur. Les exécutions en cours finissent sur leur version, les suivantes
prennent la nouvelle, sans redémarrer Newton.

Les agents sont lancés avec les noms courts des modèles (`fable`, `opus`, `sonnet`, `haiku`), que le CLI traduit vers
la version la plus récente qu'il connaît : un CLI à jour donne la dernière version de chaque modèle. « Dernière version »
s'entend pour le canal de mise à jour configuré dans le CLI.

« Réglages » › « Claude CLI » montre la version en service, la date de la dernière vérification et, si elle a échoué,
son erreur (tokens masqués). Un échec n'arrête rien : les agents tournent avec la version en place, et la vérification
suivante a lieu 2 heures plus tard.

L'instance de test (`--test`) et la copie isolée de l'audit ne mettent jamais le CLI à jour.

## Mise à jour

Every 15 minutes, and right after merging a ticket of the Newton project, Newton compares its version with `main` of
the remote repository. When `main` is ahead, the top bar shows « ⬆ nouvelle version ».

Lancé à la main (`newton serve`, `make essai`), Newton ne fait que le signaler : `git pull && make build`, puis
redémarrer. Pour qu'il se mette à jour seul, il faut le faire lancer par son lanceur.

### Installer le lanceur, une seule fois

Trois gestes, avec Newton lancé par un service systemd utilisateur (ici `newton.service`) :

1. Construire puis installer, service arrêté ou non :

   ```bash
   make build
   ./bin/newton installer                 # --data et --addr si le service ne prend pas les défauts
   ```

2. Dans le service (`systemctl --user edit --full newton`), remplacer la ligne `ExecStart` par celle que la commande
   affiche, de la forme :

   ```ini
   ExecStart=/home/moi/.local/share/newton/maj/newton lanceur --data /home/moi/.local/share/newton --addr 127.0.0.1:7777
   ```

3. Recharger et redémarrer :

   ```bash
   systemctl --user daemon-reload
   systemctl --user restart newton
   ```

Le service doit trouver `git`, `go` et `make` : le `PATH` d'un service utilisateur ne contient souvent pas celui de
Go (`Environment=PATH=/usr/local/go/bin:/usr/local/bin:/usr/bin:/bin`, avec aussi les dossiers de `claude` et `gh`).
Sinon les réglages affichent « reportée » avec l'outil introuvable. Garder `Restart=on-failure`.

Newton reads the CI of `main` with `gh`: it must be in the `PATH` of the service and logged in (`gh auth login`).

L'interrupteur « Mise à jour automatique » des réglages est coupé au départ : lancer la première mise à jour par le
bouton, la surveiller, puis l'activer.

### Which version is installed

Newton installs **the newest commit of `main` whose CI is green**, not the head of `main` whatever its state. A CI is
green when all the checks of the commit are done, at least one succeeded and the others succeeded or were skipped.
Newton never goes back to a commit older than the running version, and looks at the 50 newest commits at most.

- **Merges in a row.** A merge during the CI of the previous commit does not hold it back: that commit is installed
  once green, without waiting for the newer one, which follows if it turns green too. A newer commit turning green
  while Newton waits for a calm moment replaces the target.
- **CI running.** The update waits, and no launch is suspended meanwhile. The CI is read again every minute. A commit
  just pushed counts as running for 3 minutes while no check has appeared.
- **CI red or cancelled.** The version is not installed: « Réglages » › « Version » says so, with a link to the CI.
  It is not a failed update, and no ticket is created. A CI started again that turns green, or a newer green commit, is
  picked up (15 minutes at most).
- **CI unreadable** (`gh` missing or logged out, no network, invalid answer, more than 100 checks on the head):
  nothing is installed automatically, the settings give the reason, and Newton tries again at the next check.
- **Repository without CI** (no check on any recent commit of `main`): the head of `main` is installed, once no check
  appeared within 3 minutes. In a repository with a CI, a commit without any check (`[skip ci]`) is never installed
  automatically. A local remote repository has no CI to read: its head is installed, without `gh`.

A target whose installation failed is not retried on its own, and Newton does not fall back to an older commit.

**« Mettre à jour maintenant »**, whether the automatic update is on or off:

- with a green commit available, installs it at the first calm moment, even if the head is red or running;
- else, while a CI is running, records the request: the first commit to turn green is installed. The request
  survives new merges. If every commit ends without a green CI, it is dropped and the settings say so;
- else (red, unreadable, or no check), shows a warning with the commit and the state of its CI. « Installer quand
  même » installs that commit: the agreement covers it alone, and only a newer green commit replaces it. The same
  warning appears if the CI becomes unreadable while a request waits.

### Ce que fait une mise à jour

An update waits for a calm moment (no running agent, no queued command, no integration) and interrupts nothing.
Newton then builds the chosen commit in `<données>/maj/source` and stops; the launcher backs up the database, starts the new
version and checks it (2 minutes at most). If it does not start or fails the check, the launcher restores the database
and restarts the previous version. A failure creates a bug ticket in the Newton project, and that version is not
retried on its own. The repository you develop in is only read.

**Suspended launches.** When an update, automatic or requested with « Mettre à jour maintenant », has waited 10 minutes
for a calm moment, Newton launches no new agent: no ticket run, no Éclaireur, no audit pass (a newer green commit does
not restart the delay, and is the one installed). The delay starts only once there is a commit to install: waiting for
the CI never suspends anything. Nothing else is suspended: running agents finish, their queued
commands are served, integrations run, and your actions are accepted (what needs an agent waits, nothing is lost).
The update starts as soon as nothing is running. There is no limit to the suspension itself: a run that never ends
keeps it until you resume.

**Delay between two suspensions.** After a successful automatic update, Newton does not suspend launches for another
automatic update before a delay, counted from the end of that update. « Réglages » › « Version » › « Suspension des
lancements » sets it in whole hours, from 0 to 24 (3 by default; 0 means no delay). A new value applies at once,
without a restart, still counted from the last successful automatic update; raising it does not lift a suspension
already in place. During the delay, the update installs as soon as nothing is running, and the newer versions merged
meanwhile are installed in one go. Once the delay is over, launches are suspended as soon as the update has waited 10
minutes, including the time it waited during the delay. The delay survives restarts. An update asked for with the
button (« Mettre à jour maintenant », « Installer quand même », « Réessayer cette version ») ignores the delay, and
neither starts nor moves one; a failed or postponed update starts none. The button stays « Mise à jour demandée »,
greyed out, while an automatic update waits, delay included. While the delay holds a waiting update back,
« Réglages » › « Version » says which version is ready and from when Newton may suspend launches.

The technical journal (« Mesures » and `newton mesures journal`) notes each suspension: « Lancements suspendus »
(`suspension_debut`) when it starts and « Fin de suspension » (`suspension_fin`), with its cause, when it ends. A
suspension cut short by a brutal stop gets its end at the next start.

Launches resume on their own:

- after a successful update, in the new version;
- after a failed one (build, or rollback);
- when the update is postponed (the build could not be tried); the retry waits a new 10 minutes;
- when you switch « Mise à jour automatique » off (for an automatic update);
- whenever no update is pending any more.

Meanwhile, every page shows a banner in the top bar (« Lancements suspendus pour une mise à jour ») with what Newton
still waits for, and « Réglages » › « Version » shows the same. **« Reprendre les lancements »**, on both, lets agents
start again at once: the update stays pending, and suspends them again after 10 more minutes without a calm moment.

| Chemin, sous `<données>/maj/` | Contenu |
|---|---|
| `newton` | Lien vers la version en service : la cible de `ExecStart` |
| `versions/<commit>/` | Exécutables installés (5 gardés) |
| `sauvegardes/` | Bases sauvegardées, tokens compris (5 gardées) |
| `source/` | Clone où Newton construit |
| `etat.json` | Bascule en cours et dernier résultat |

### Mettre à jour le lanceur, et limites

- Le lanceur reste celui de la version présente au dernier démarrage du service : `systemctl --user restart newton`
  après une mise à jour le remplace.
- Après la confirmation, pas de retour arrière : une version qui plante plus tard est redémarrée telle quelle.
- Seule la base est sauvegardée et restaurée.
- Pour revenir à la main : arrêter le service, `make build` de la version voulue puis `./bin/newton installer`. Une
  base migrée par une version plus récente est refusée : remettre d'abord une copie de `maj/sauvegardes/` à la place
  de `newton.db`, en supprimant `newton.db-wal` et `newton.db-shm`.

## Développement

```bash
make test   # tests
make lint   # formatage (gofmt) et analyse statique (go vet)
make check  # lint, tests, test des scripts et construction
make essai  # instance de test
```

Les tests n'appellent jamais le vrai CLI : ils utilisent `cmd/fakeclaude`.

**Temporary files of the `cmd/newton` tests.** Each run works under one directory of the temporary directory, `nct-*`,
which holds everything its tests create. It is removed, and the processes started by the tests are stopped, when the
run ends, including on Ctrl-C, SIGTERM or `-test.timeout`; the guards of the browser tests get up to 10 s to stop
their Chrome first. A run killed with SIGKILL leaves it: the next run of these tests removes it, without touching the
directory of a run still going. The `claude-interdit-*` directories left by older versions of the tests are removed
the same way. `Test…` directories left before are not.

Les tests du plafond réel (systemd utilisateur, cgroups, Docker réservé) se sautent d'eux-mêmes, avec la raison, sur une
machine qui ne les permet pas (CI comprise). Pour les lancer, avec des `--- PASS` et non des `--- SKIP` :

```bash
go test -timeout 0 -count=1 -v -run 'Cap|Real' ./internal/quota ./internal/engine ./internal/dockerproxy ./cmd/newton
```

**Instance de test** (`make essai`, ou `./bin/newton serve --test`) : sur `127.0.0.1:7778`, dans un dossier de données
temporaire effacé à l'arrêt, avec le faux CLI (`bin/fakeclaude`) et deux abonnements, « essai » et « essai 2 ». Tous les agents réussissent
et le Développeur commite un fichier. Elle refuse les dépôts qui ne sont pas locaux, le dossier de données réel, et tout dossier de données dont un projet
pointe ailleurs que dans ce dossier. Un dépôt local ajouté est d'abord copié dans ses données : les fusions vont dans
cette copie, jamais dans le dépôt donné. Elle n'appelle jamais `gh`, ne met pas le CLI Claude à jour et ignore `NEWTON_DATA`.
It installs no design skill: its Designer gets the one in `<data>/skills/frontend-design.md` if that file is there.
Ajouter le projet Newton (le dossier source, ou un dépôt local qui a le même `origin`) y crée une proposition
d'exemple, une seule fois. Elle ne lance **aucun audit automatique** (l'automatique est couvert par les tests du
moteur). Un bandeau rayé la distingue de l'instance réelle. Pour recetter un ticket de Newton sans toucher à ton instance.
It has no Docker by default: « Réglages » shows « absent » and Docker calls from its agents fail. To give it one, and see
« disponible », set `NEWTON_DOCKER_SOCK` explicitly at launch.

*Rejouer une bascule d'abonnement.* Le dossier de données est affiché au démarrage ; son sous-dossier `scenario/`
accepte deux fichiers témoins, consommés à l'usage :

- `touch <données>/scenario/coupure` : le prochain appel d'un agent de ticket est coupé par le quota (l'Éclaireur
  n'est pas touché). Le fichier peut contenir le nombre de secondes avant la réinitialisation (120 par défaut), par
  exemple `echo 60 > <données>/scenario/coupure`. Avec les deux abonnements autorisés, la reprise part aussitôt sur
  « essai 2 », dans la même session (chemin du transcript et `--allow-account-switch`).
- `touch <données>/scenario/refus` en plus : la reprise sous l'autre abonnement est refusée. Le journal du ticket montre
  l'exécution refusée, puis une session neuve sur le même abonnement.
- Sans autre abonnement : mets le poids d'« essai 2 » à 0 pour le projet (page du projet, « Abonnements »), puis pose
  `coupure`. Le ticket attend la réinitialisation, puis reprend seul sur « essai », par identifiant de session.

Chaque appel du faux CLI est enregistré dans `<données>/scenario/appels/<agent>.<n>.json` (arguments, dossier de
configuration, token) : on y lit le chemin du transcript, `--allow-account-switch` et l'abonnement utilisé.
Sans ces fichiers témoins, tous les agents réussissent.

*Replaying an audit.* On the test instance, add the Newton project and click « Lancer un audit »: five runs of the Auditeur
follow each other (four passes, then the selection). The passes find 7 candidates (3 from fiabilité, 3 from tokens, 1 from
ergonomie with its screenshot; usage finds nothing): 5 proposals are created and the block says « 5 propositions créées, 2
gardées pour le prochain audit, aucune écartée. » Launch a second audit: the 2 kept candidates are created, the ergonomics
one with its screenshot and its origin « audit 1 », and the 7 subjects found again are discarded. Chrome must be installed.
Instead of this second audit, click « Nouvelle sélection dans la réserve »: a single run of the Auditeur creates the 2 kept
candidates, the block says « 2 propositions créées, aucun candidat gardé en réserve, aucun écarté. » and the button becomes
disabled.
The fake CLI computes the selection from its prompt. Two witness files in `<données>/scenario/`, valid as long as they exist:

- `touch <données>/scenario/audit-vide`: no pass finds anything (« Rien à proposer » when the reserve is empty; otherwise the
  selection still runs on the reserve).
- `touch <données>/scenario/audit-echec`: every step fails; `echo usage > <données>/scenario/audit-echec` fails the usage pass
  only (`fiabilite`, `usage`, `tokens`, `ergonomie` or `selection`). After the second failure, remove the file and click
  « Relancer » in « À traiter ».
The repository CI (GitHub Actions, `.github/workflows/ci.yml`) runs on each push to `main` and on each pull request:
`make lint`, `make test-scripts`, `make build` and three test steps:

1. `go test -timeout 0 -race -short ./...`: race detector, long tests (browser tests among them) skipped;
2. `go test -timeout 0 -count=1 -run '^TestMesuresUnderOneSecond$' ./internal/web`: this test checks a response time on a large
   history, so it skips itself under `-race` and runs here without it;
3. `go test -timeout 0 -count=1 -v -run '^TestWeighLongHistoryUnderTwoCPUSeconds$' ./internal/engine`: the CPU time taken to weigh a
   command on a long history, also skipped under `-race`. The step fails if the test did not actually run and pass
   (renamed, removed or skipped).

Unlike the CI, `make check` runs every test, without the race detector.

Go tests have no time limit (`-timeout 0`), locally and in the CI: Go's default would stop a package after 10 minutes.
A stuck test therefore never stops on its own: interrupt it by hand (Ctrl+C, or cancel the CI run).

## Documentation

- Design : [docs/superpowers/specs/2026-12-20-newton-design.md](docs/superpowers/specs/2026-12-20-newton-design.md)
- Plans : [docs/superpowers/plans/](docs/superpowers/plans/)
- Conventions for agents and contributors: [CLAUDE.md](CLAUDE.md)
