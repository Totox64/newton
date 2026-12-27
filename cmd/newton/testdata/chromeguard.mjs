// Trial script of the browser guard (chromeguard_test.go): starts Chrome and stops it like the other scripts.
//   node chromeguard.mjs <Chrome executable> <exit code | wait> [file to wait for before stopping]
// Prints the PIDs of node and Chrome, the profile path, then "prêt" once Chrome is up.
// Exit code: the one asked for, or 77 when Chrome cannot start here.
import { spawn } from "node:child_process";
import { existsSync, mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

const [chrome, mode, go] = process.argv.slice(2);
const sleep = ms => new Promise(r => setTimeout(r, ms));

const profile = mkdtempSync(join(tmpdir(), "newton-chrome-"));
const proc = spawn(chrome, ["--headless=new", "--no-sandbox", "--disable-gpu", "--remote-debugging-port=0", "--user-data-dir=" + profile, "--no-first-run", "about:blank"], { stdio: "ignore" });
const gone = new Promise(r => proc.once("exit", r));
async function stop() {
  proc.kill("SIGKILL");
  await gone;
  rmSync(profile, { recursive: true, force: true, maxRetries: 10, retryDelay: 100 });
}
console.log("node " + process.pid);
console.log("chrome " + proc.pid);
console.log("profil " + profile);

const portFile = join(profile, "DevToolsActivePort");
for (let i = 0; i < 150 && !existsSync(portFile); i++) await sleep(100);
if (!existsSync(portFile)) { console.log("Chrome n'a pas démarré"); await stop(); process.exit(77); }
console.log("prêt");
if (mode === "wait") for (;;) await sleep(1000);
while (go && !existsSync(go)) await sleep(50);
await stop();
process.exit(Number(mode));
