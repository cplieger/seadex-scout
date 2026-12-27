import { checkDOM } from "@cplieger/ui/testing";
import { afterEach, beforeEach, expect } from "vitest";

// Under hooks: "stack" a test's own afterEach runs before this one and may remove what the test
// rendered, so every element attached or restyled during the test is kept and checked as it is.
const touched = new Set<Element>();

function keep(records: MutationRecord[]): void {
  for (const record of records) {
    if (record.target instanceof Element) {
      touched.add(record.target);
    }
    for (const node of record.addedNodes) {
      if (node instanceof Element) {
        touched.add(node);
      }
    }
  }
}

const observer = new MutationObserver(keep);
observer.observe(document, {
  subtree: true,
  childList: true,
  attributes: true,
  attributeFilter: ["class", "style", "is", "data-cp-icon"],
});

beforeEach(() => {
  observer.takeRecords();
  touched.clear();
});

// The runner's own <style> sits in the head before any test, so the head is read only for what a
// test adds there, and the root element only for its own attributes.
function root(el: Element): Element {
  return el === document.documentElement || el === document.head
    ? (el.cloneNode(false) as Element)
    : el;
}

afterEach(() => {
  keep(observer.takeRecords());
  const findings = new Set(
    [document.body, ...[...touched].map(root)]
      .flatMap((r) => checkDOM(r))
      .map((f) => `${f.rule} ${f.where}: ${f.detail}`),
  );
  touched.clear();
  expect(findings, "a class, inline style, element or sheet outside @cplieger/ui").toEqual(
    new Set(),
  );
});
