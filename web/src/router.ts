import { bus } from "./bus.js";
import { buildPath, parseRoute, type Route } from "./route-path.js";

/**
 * Renders the current location, then every `nav:route` command and back or forward step, until the
 * returned stop runs. A non-canonical location is replaced with its canonical form before the first
 * render, so the address bar always shows what `buildPath` would write.
 */
export function startRouter(render: (route: Route) => void): () => void {
  const showLocation = (): void => {
    const here = location.pathname + location.search + location.hash;
    const route = parseRoute(here);
    const canonical = buildPath(route);
    if (canonical !== here) {
      history.replaceState(null, "", canonical);
    }
    render(route);
  };

  const offNav = bus.on("nav:route", (cmd) => {
    const path = buildPath(cmd.route);
    if (cmd.replace === true) {
      history.replaceState(null, "", path);
    } else {
      history.pushState(null, "", path);
    }
    render(parseRoute(path));
  });
  window.addEventListener("popstate", showLocation);
  showLocation();

  return () => {
    offNav();
    window.removeEventListener("popstate", showLocation);
  };
}
