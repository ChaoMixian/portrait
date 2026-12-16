import { expect, test } from "bun:test";
import { createTranslator, pluginLocale } from "./i18n";

const messages = {
  "en-US": { greeting: "Hello, {name}", fallback: "English" },
  "zh-CN": { greeting: "你好，{name}" },
};

test("exact locale and interpolation", () => {
  expect(createTranslator("zh-CN", messages)("greeting", { name: "Portrait" })).toBe("你好，Portrait");
});

test("language fallback before English", () => {
  expect(pluginLocale("zh-TW", { zh: { hello: "你好" }, "en-US": { hello: "Hello" } })).toBe("zh");
});

test("missing keys fall back to English", () => {
  expect(createTranslator("zh-CN", messages)("fallback")).toBe("English");
});
