export function render(host: HTMLElement): void {
  const p = document.createElement("p");
  (p as unknown as { className: string }).className = "sx-card";
  host.append(p);
}
