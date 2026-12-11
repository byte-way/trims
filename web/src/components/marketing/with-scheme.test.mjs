// Run with: node --test src/components/marketing/with-scheme.test.mjs
// Transpiles the real module with the project's TypeScript and runs it, so no
// test runner is needed.
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import test from "node:test";
import vm from "node:vm";
import ts from "typescript";

function load() {
  const file = fileURLToPath(new URL("./with-scheme.ts", import.meta.url));
  const output = ts.transpileModule(readFileSync(file, "utf8"), {
    compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
  }).outputText;
  const mod = { exports: {} };
  vm.runInNewContext(output, { module: mod, exports: mod.exports }, { filename: file });
  return mod.exports.withScheme;
}

const withScheme = load();

test("adds https:// to a link typed without a scheme", () => {
  assert.equal(withScheme("example.com"), "https://example.com");
  assert.equal(withScheme("  example.com/spring?utm_source=x  "), "https://example.com/spring?utm_source=x");
  assert.equal(withScheme("www.example.com"), "https://www.example.com");
});

test("treats host:port as a host, not a scheme", () => {
  assert.equal(withScheme("example.com:8080/launch"), "https://example.com:8080/launch");
});

test("keeps an explicit http or https scheme as typed", () => {
  assert.equal(withScheme("http://example.com"), "http://example.com");
  assert.equal(withScheme("HTTPS://Example.com/A"), "HTTPS://Example.com/A");
});

test("never rewrites a dangerous scheme into an https URL", () => {
  // These must reach the server unchanged so its scheme check refuses them.
  for (const raw of ["javascript:alert(1)", "JavaScript:alert(1)", "data:text/html,hi", "vbscript:x", "file:///etc/passwd", "mailto:a@b.co"]) {
    assert.equal(withScheme(raw), raw.trim());
  }
});

test("leaves empty input empty", () => {
  assert.equal(withScheme(""), "");
  assert.equal(withScheme("   "), "");
});
