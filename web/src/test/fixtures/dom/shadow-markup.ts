export function render(host: HTMLElement): void {
  const page = new DOMParser().parseFromString(
    '<p class="app-badge" style="color: red">x</p><style>p { gap: 1rem }</style>',
    "text/html",
  );
  host.attachShadow({ mode: "open" }).append(...page.body.childNodes);
}
