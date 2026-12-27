// Preloaded into navigateur.mjs by TestLiveUpdateInBrowserLeavesNoFiles (NODE_OPTIONS=--import): cuts the script
// right after it has written archive.zip, the way NEWTON_CUT says ("error" or a signal name).
import fs from "node:fs";
import { syncBuiltinESMExports } from "node:module";
import { tmpdir } from "node:os";
import { basename, dirname, join } from "node:path";

const write = fs.writeFileSync;
fs.writeFileSync = (file, ...rest) => {
  write(file, ...rest);
  if (basename(String(file)) !== "archive.zip") return;
  // The witness tells the test that the files existed when the script was cut. It goes above the private temporary
  // directory of the browser guard, which is removed with everything in it.
  write(join(dirname(tmpdir()), "cut-witness"), fs.readdirSync(dirname(String(file))).join("\n"));
  const cut = process.env.NEWTON_CUT;
  if (cut === "error") throw new Error("coupure provoquée par le test");
  // Ctrl-C reaches the test, the parent of the browser guard, but not the script, which has its own process group.
  if (cut === "SIGINT") {
    const stat = fs.readFileSync(`/proc/${process.ppid}/stat`, "utf8");
    process.kill(Number(stat.slice(stat.lastIndexOf(")") + 2).split(" ")[1]), cut);
    return;
  }
  process.kill(process.pid, cut);
};
syncBuiltinESMExports();
