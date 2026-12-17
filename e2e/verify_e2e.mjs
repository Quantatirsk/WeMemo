import { execFileSync } from "node:child_process";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const root = path.resolve(__dirname, "..");
const binName = process.platform === "win32" ? "wememo.exe" : "wememo";
const bin = path.join(root, binName);

function run(cmd, args, opts = {}) {
  return execFileSync(cmd, args, {
    cwd: root,
    encoding: "utf8",
    stdio: ["ignore", "pipe", "pipe"],
    ...opts,
  });
}

function assert(cond, msg) {
  if (!cond) {
    throw new Error(`ASSERTION FAILED: ${msg}`);
  }
}

console.log("1. Running TypeScript typecheck & checking Vite production bundle (dist/)...");
run("bun", ["run", "typecheck"], { stdio: "inherit" });
assert(fs.existsSync(path.join(root, "dist", "index.html")), "dist/index.html missing");
assert(fs.existsSync(bin), `compiled binary ${binName} missing`);

console.log("2. Checking CLI flags (--version, --doctor, --key-status)...");
const verOut = run(bin, ["--version"]);
assert(
  verOut.includes("企微拾光") &&
    verOut.includes("WeMemo") &&
    verOut.includes("0.0.1") &&
    verOut.includes("Quant") &&
    verOut.includes("pengzhia@gmail.com") &&
    verOut.includes("https://github.com/Quantatirsk/WeMemo") &&
    verOut.includes("仅供学习研究使用"),
  `unexpected --version output: ${verOut}`,
);

const docOut = run(bin, ["--doctor"]);
assert(docOut.includes("环境") || docOut.includes("三峡行云") || docOut.includes("数据库"), `unexpected --doctor output: ${docOut}`);

const ksOut = run(bin, ["--key-status"]);
assert(ksOut.length > 0, "--key-status returned empty output");
// Security invariant: never leak raw hex keys in CLI output (strip file paths first so profile hashes don't false-positive).
const ksWithoutPaths = ksOut
  .split("\n")
  .map((line) => line.replace(/\/[^\s(]+/g, ""))
  .join("\n");
assert(!/\"key\"\s*:\s*\"[0-9a-fA-F]{32}\"/i.test(ksOut), "JSON key secret leaked in --key-status output!");
assert(!/\b[0-9a-fA-F]{32,64}\b/.test(ksWithoutPaths), "raw hex key leaked in --key-status output!");

console.log("3. Checking author attribution, license & non-commercial disclaimer...");
const aboutSrc = fs.readFileSync(path.join(root, "src", "components", "AboutModal.tsx"), "utf8");
assert(
  aboutSrc.includes("Quant") &&
    aboutSrc.includes("pengzhia@gmail.com") &&
    aboutSrc.includes("https://github.com/Quantatirsk/WeMemo"),
  "AboutModal missing author or repo info",
);
assert(aboutSrc.includes("仅供学习研究使用，严禁作为商业用途"), "AboutModal missing non-commercial disclaimer");

const readmeSrc = fs.readFileSync(path.join(root, "README.md"), "utf8");
assert(readmeSrc.includes("WeMemo") && readmeSrc.includes("Quant") && readmeSrc.includes("pengzhia@gmail.com"), "README.md missing WeMemo / author info");
assert(readmeSrc.includes("仅供学习研究使用") && readmeSrc.includes("严禁"), "README.md missing non-commercial disclaimer");
assert(fs.existsSync(path.join(root, "LICENSE")), "LICENSE file missing");

console.log("4. Verifying full Go test suite with race detector...");
run("go", ["test", "-race", "-count=1", "./..."], { stdio: "inherit" });

console.log("\n✅ ALL wememo E2E CHECKS PASSED!");
