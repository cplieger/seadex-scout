const markup =
  '<div><template shadowrootmode="closed"><p class="sx-card" style="color: red">x</p><style>p { gap: 1rem }</style></template></div>';

export function render(host: HTMLElement): void {
  host.append(...Document.parseHTMLUnsafe(markup).body.childNodes);
}
