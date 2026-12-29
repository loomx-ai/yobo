import chinese from "../../../../../shared/test-data/chinese.json" with { type: "json" };
import assert from "node:assert/strict";
import test from "node:test";
import { unified } from "unified";
import remarkParse from "remark-parse";
import type { Root, RootContent } from "mdast";
import { findWebLinks, messageMarkdownPlugins, webURL } from "./web-links.ts";

const parser = unified().use(remarkParse).use(messageMarkdownPlugins);
const linkURLs = (node: Root | RootContent): string[] => {
  if (node.type === "link") return [node.url];
  return "children" in node ? node.children.flatMap(linkURLs) : [];
};
const markdownLinks = (text: string) => linkURLs(parser.runSync(parser.parse(text)) as Root);

test("recognizes bare domains, Chinese punctuation, paths and query strings without changing text", () => {
  const text = `${chinese["Visit"]} baidu.com，${chinese["Or"]}（www.aliyun.com/path?q=1&b=2）。${chinese["Also see"]} https://example.dev/${chinese["Chinese path"]}。`;
  const links = findWebLinks(text);
  assert.deepEqual(links.map((link) => link.text), ["baidu.com", "www.aliyun.com/path?q=1&b=2", `https://example.dev/${chinese["Chinese path"]}`]);
  for (const link of links) assert.equal(text.slice(link.start, link.end), link.text);
  assert.deepEqual(links.map((link) => link.href), ["https://baidu.com/", "https://www.aliyun.com/path?q=1&b=2", "https://example.dev/%E4%B8%AD%E6%96%87%E8%B7%AF%E5%BE%84"]);
  assert.deepEqual(findWebLinks(`${chinese["Visit"]}aliyun.com`), [{ start: 2, end: 12, text: "aliyun.com", href: "https://aliyun.com/" }]);
  assert.equal(findWebLinks("http://localhost:8080/path")[0].href, "http://localhost:8080/path");
});

test("does not turn emails, files, versions or unsafe protocols into web links", () => {
  assert.deepEqual(findWebLinks("me@example.com first.last@example.com index.ts v1.2.3 ./example.com /tmp/example.com"), []);
  for (const value of ["javascript:alert(1)", "data:text/html,x", "file:///tmp/file", "ftp://example.com", "https://user:password@example.com", "not a URL"]) assert.equal(webURL(value), null);
  assert.equal(webURL("//example.com/path"), "https://example.com/path");
});

test("keeps an unqualified Markdown delivery filename as text in the draft and message", () => {
  const text = `github-trending-daily-2026-11-10.md ${chinese["What is this path"]}？`;
  assert.deepEqual(findWebLinks(text), []);
  assert.deepEqual(markdownLinks(text), []);
  const filenames = "README.MD，release.v2.md、build.sh、main.rs、script.py、layout.ai、bundle.app、docs/report.md";
  assert.deepEqual(findWebLinks(filenames), []);
  assert.deepEqual(markdownLinks(filenames), []);
  const paths = String.raw`C:\Users\me\example.com ${chinese["And"]} example.com\report.md`;
  assert.deepEqual(findWebLinks(paths), []);
  assert.deepEqual(markdownLinks(paths), []);
});

test("explicit web addresses can use ambiguous suffixes or point to files", () => {
  const text = "https://example.md/、https://loomx.ai、www.example.com/report.md";
  const hrefs = ["https://example.md/", "https://loomx.ai/", "https://www.example.com/report.md"];
  assert.deepEqual(findWebLinks(text).map((link) => link.href), hrefs);
  assert.deepEqual(markdownLinks(text), hrefs);
});

test("bare addresses require an allowed hostname suffix, regardless of the site name", () => {
  const text = "fresh-name.COM docs.new-name.org another-name.cn new-name.co.uk www.example.museum report.com.md sample.xn--p1ai https://example.museum";
  const hrefs = [
    "https://fresh-name.com/",
    "https://docs.new-name.org/",
    "https://another-name.cn/",
    "https://new-name.co.uk/",
    "https://example.museum/",
  ];
  assert.deepEqual(findWebLinks(text).map((link) => link.href), hrefs);
  assert.deepEqual(markdownLinks(text), hrefs);
});

test("autolinking preserves existing link labels and inline code without nested links", () => {
  const tree = parser.runSync(parser.parse("[baidu.com](https://example.com) `aliyun.com` plain.com")) as any;
  const children = tree.children[0].children;
  assert.equal(children[0].children[0].type, "text");
  assert.equal(children[0].url, "https://example.com");
  assert.equal(children[2].type, "inlineCode");
  assert.equal(children[4].url, "https://plain.com/");
});

test("links in table cells keep Chinese punctuation and column delimiters out of the URL", () => {
  const text = `| ${chinese["Project"]} | ${chinese["Address"]} |\n| --- | --- |\n| [Yobo](https://github.com/loomx-ai/yobo) | ${chinese["Visit"]}www.example.com/${chinese["Document"]}。 |\n| \`not-a-link.com\` | **aliyun.com** |`;
  assert.deepEqual(markdownLinks(text), [
    "https://github.com/loomx-ai/yobo",
    "https://www.example.com/%E6%96%87%E6%A1%A3",
    "https://aliyun.com/",
  ]);
});
