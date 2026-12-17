// Configuration of Z-Wave JS Server for Ion (see docs/zwave.md):
//
//   npx @zwave-js/server@3 /dev/ttyACM0 --config examples/zwave-js/config.cjs
//
// Data (network keys and zwave-js cache) live in $ZWAVE_JS_DIR, by default
// the "zwave-js" folder at the root of Ion. The keys are created on the first
// start in keys.json. KEEP THAT FILE (and back it up): without it, every
// device included with security has to be excluded and included again.
const fs = require("fs");
const path = require("path");
const crypto = require("crypto");

const dir = process.env.ZWAVE_JS_DIR || path.join(__dirname, "..", "..", "zwave-js");
fs.mkdirSync(path.join(dir, "cache"), { recursive: true });

const keysFile = path.join(dir, "keys.json");
const names = ["S0_Legacy", "S2_Unauthenticated", "S2_Authenticated", "S2_AccessControl"];
let keys = {};
if (fs.existsSync(keysFile)) {
  keys = JSON.parse(fs.readFileSync(keysFile, "utf8"));
}
let created = false;
for (const k of [...names, "LR_S2_Authenticated", "LR_S2_AccessControl"]) {
  if (!keys[k]) {
    keys[k] = crypto.randomBytes(16).toString("hex");
    created = true;
  }
}
if (created) {
  fs.writeFileSync(keysFile, JSON.stringify(keys, null, 2) + "\n", { mode: 0o600 });
  console.log(`Z-Wave network keys written to ${keysFile}: back this file up.`);
}

module.exports = {
  securityKeys: Object.fromEntries(names.map((k) => [k, keys[k]])),
  securityKeysLongRange: {
    S2_Authenticated: keys.LR_S2_Authenticated,
    S2_AccessControl: keys.LR_S2_AccessControl,
  },
  storage: { cacheDir: path.join(dir, "cache") },
  logConfig: { enabled: true, level: process.env.ZWAVE_JS_LOG || "info" },
  // Report the new value right after a command (needed when several clients listen).
  emitValueUpdateAfterSetValue: true,
};
