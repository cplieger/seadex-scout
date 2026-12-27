export function render(host: HTMLElement): void {
  const style = document.createElementNS("http://www.w3.org/1999/xhtml", "style");
  style.setAttribute("data-vite-dev-id", "x");
  style.textContent = "p { gap: 1rem }";
  host.append(style);
}
