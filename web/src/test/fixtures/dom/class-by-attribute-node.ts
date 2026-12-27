export function render(host: HTMLElement): void {
  const p = document.createElement("p");
  const attr = document.createAttribute("class");
  attr.value = "sx-card";
  p.setAttributeNode(attr);
  host.append(p);
}
