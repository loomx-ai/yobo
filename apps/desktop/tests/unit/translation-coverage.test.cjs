const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const test = require("node:test");
const ts = require("typescript");
const simplified = require("../../../shared/locales/zh-CN.json");
const traditional = require("../../../shared/locales/zh-TW.json");

test("each UI key has an explicit, nonempty translation with the same placeholders", () => {
  const slots = (s) => (s.match(/\{\w+\}/g) || []).sort();
  for (const key of new Set([...Object.keys(simplified), ...Object.keys(traditional)])) {
    for (const [locale, catalog] of Object.entries({ "zh-CN": simplified, "zh-TW": traditional })) {
      assert.ok(Object.hasOwn(catalog, key) && catalog[key].trim(), `${locale}: ${key}`);
      assert.deepEqual(slots(catalog[key]), slots(key), `${locale}: ${key}`);
    }
  }
});

test("desktop copy goes through translation, including native menus and accessible labels", () => {
  const desktop = path.resolve(__dirname, "../..");
  const files = ["main.cjs", ...fs.readdirSync(path.join(desktop, "main")).map(file => path.join("main", file)), ...fs.readdirSync(path.join(desktop, "src"), { recursive: true })
    .filter((p) => /\.tsx?$/.test(p) && !p.endsWith(".test.ts")).map((p) => path.join("src", p))];
  const failures = [];
  for (const file of files) {
    const source = ts.createSourceFile(file, fs.readFileSync(path.join(desktop, file), "utf8"), ts.ScriptTarget.Latest, true);
    function check(node, translated) {
      if (!node) return;
      if (ts.isJsxExpression(node) || ts.isParenthesizedExpression(node)) return check(node.expression, translated);
      if (ts.isConditionalExpression(node)) {
        check(node.whenTrue, translated);
        check(node.whenFalse, translated);
      } else if (ts.isBinaryExpression(node)) {
        const operator = node.operatorToken.kind;
        if ([ts.SyntaxKind.PlusToken, ts.SyntaxKind.BarBarToken, ts.SyntaxKind.QuestionQuestionToken].includes(operator)) {
          check(node.left, translated);
          check(node.right, translated);
        } else if (operator === ts.SyntaxKind.AmpersandAmpersandToken) check(node.right, translated);
      } else if (ts.isJsxText(node) || ts.isStringLiteralLike(node) || ts.isTemplateExpression(node)) {
        const literal = ts.isTemplateExpression(node) ? [node.head.text, ...node.templateSpans.map((s) => s.literal.text)].join("") : node.text;
        if (translated ? Object.hasOwn(simplified, literal) && Object.hasOwn(traditional, literal) : !/\p{L}/u.test(literal)) return;
        const { line } = source.getLineAndCharacterOfPosition(node.getStart(source));
        failures.push(`${file}:${line + 1}: ${translated ? "missing translation" : "untranslated UI text"}: ${literal.trim()}`);
      }
    }
    function visit(node) {
      if (file.endsWith(".cjs") && ts.isPropertyAssignment(node) && ["label", "title"].includes(node.name.getText(source)))
        check(node.initializer, false);
      if (ts.isCallExpression(node) && ts.isIdentifier(node.expression) && ["t", "nativeText"].includes(node.expression.text))
        check(node.arguments[0], true);
      if (ts.isJsxText(node) || (ts.isJsxExpression(node) && !ts.isJsxAttribute(node.parent))) check(node, false);
      if (ts.isJsxAttribute(node) && ["alt", "title", "placeholder", "label", "aria-label", "aria-description", "aria-valuetext"].includes(node.name.getText(source)))
        check(node.initializer, false);
      ts.forEachChild(node, visit);
    }
    visit(source);
  }
  assert.deepEqual(failures, []);
});
