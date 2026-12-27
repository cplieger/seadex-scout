interface Named {
  className: string;
}

function name(target: Named): void {
  target.className = "sx-card";
}

export function render(host: HTMLElement): void {
  const p = document.createElement("p");
  name(p);
  host.append(p);
}
