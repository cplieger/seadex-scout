export function render(host: HTMLElement, mode: ShadowRootMode): void {
  const root = host.attachShadow({ mode });
  root.setHTMLUnsafe("<p>x</p>");
  const attr = document.createAttribute("class");
  attr.value = "sx-card";
  root.firstElementChild?.setAttributeNode(attr);
}
