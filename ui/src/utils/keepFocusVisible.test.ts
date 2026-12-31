import { expect, it } from "vitest";

import page from "../../index.html?raw";

// Browsers apply only the last viewport tag, so a second one would undo this.
it("has one viewport tag, which makes room for the keyboard", () => {
  const tags = page.match(/<meta\s[^>]*name="viewport"[^>]*>/g);
  expect(tags).toHaveLength(1);
  expect(tags![0]).toContain("interactive-widget=resizes-content");
});
