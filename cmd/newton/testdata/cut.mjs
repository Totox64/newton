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
  // The witness tells the test that the files existed when the script was cut.
  write(join(tmpdir(), "cut-witness"), fs.readdirSync(dirname(String(file))).join("\n"));
  const cut = process.env.NEWTON_CUT;
  if (cut === "error") throw new Error("coupure provoquée par le test");
  // Ctrl-C reaches the test too, which is the parent of this process.
  if (cut === "SIGINT") process.kill(process.ppid, cut);
  process.kill(process.pid, cut);
};
syncBuiltinESMExports();
