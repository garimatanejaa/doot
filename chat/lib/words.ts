const SKIP = new Set(
  "a an and are as at be by can could did do does for from get gets had has have how i if in into is it its me my of on or our past please should so such than that the their them there they this to us was we were what when which will with would you your".split(
    " ",
  ),
);

/** Lowercase word stems, without filler words: enough to match a question to a topic. */
export function words(text: string): string[] {
  return (
    text
      .toLowerCase()
      .replace(/on[\s-]call/g, "oncall")
      .match(/[\p{L}\p{N}]+/gu) ?? []
  )
    .filter((w) => !SKIP.has(w))
    .map((w) => (w.length > 4 ? w.replace(/(ing|ed|es|s|e)$/, "") : w.length > 3 ? w.replace(/s$/, "") : w));
}
