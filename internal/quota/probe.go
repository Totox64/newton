package quota

import (
	"os/exec"
	"strings"
)

// AgentScopeMemory dit si le scope délégué d'un agent (WrapAgent) permet de mesurer la mémoire de chaque commande :
// le CLI doit s'y ranger dans agent/ et le contrôleur memory doit y être actif pour les groupes des commandes. Sinon
// la mesure garde la durée et le CPU, et la RAM reste « inconnue » (c'est le comportement prévu). Les essais qui
// demandent la mémoire s'en servent pour se sauter avec la raison. Rend la raison quand ce n'est pas le cas.
func (m *Manager) AgentScopeMemory() (bool, string) {
	slice, err := m.StartRun(999999)
	if err != nil {
		return false, err.Error()
	}
	defer m.FinishRun(slice)
	script := `c=/sys/fs/cgroup$(sed -n 's/^0:://p' /proc/self/cgroup); echo "cgroup=$c"; echo "controllers=$(cat "$c/../cgroup.subtree_control" 2>&1)"`
	argv := append(m.WrapAgent(slice), "sh", "-c", script)
	out, err := exec.Command(argv[0], argv[1:]...).CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err != nil {
		return false, "scope d'agent : " + err.Error() + " : " + text
	}
	if !strings.HasSuffix(strings.SplitN(text, "\n", 2)[0], "/agent") {
		return false, "le CLI n'a pas pu se ranger dans agent/ : " + text
	}
	if !strings.Contains(text, "memory") {
		return false, "le contrôleur memory n'est pas actif dans le scope de l'agent : " + text
	}
	return true, ""
}
