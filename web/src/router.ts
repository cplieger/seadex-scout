import { findingsGet } from "./api/client.gen.js";
import { bus } from "./bus.js";
import { buildPath, parseRoute, type Route } from "./route-path.js";

/**
 * Renders the current location, then every `nav:route` command and back or forward step, until the
 * returned stop runs. A finding's address is replaced with its entry's, or with the Overview's when no
 * alert told of it; a failed read shows the Overview and keeps the address. A non-canonical location is replaced with its canonical form before the first
 * render, so the address bar always shows what `buildPath` would write.
 */
export function startRouter(render: (route: Route) => void): () => void {
  let shown = 0;
  const show = (route: Route): void => {
    const turn = ++shown;
    if (route.name !== "finding") {
      render(route);
      return;
    }
    void findingsGet({ finding: route.finding }).then((r) => {
      if (turn !== shown) {
        return;
      }
      const to: Route = r.ok
        ? { name: "entry", alId: r.data.al_id, tab: "copies", arr: r.data.arr }
        : { name: "overview" };
      if (r.ok || (r.failure === "http" && r.code === "not_found")) {
        history.replaceState(null, "", buildPath(to));
      }
      show(to);
    });
  };
  const showLocation = (): void => {
    const here = location.pathname + location.search + location.hash;
    const route = parseRoute(here);
    const canonical = buildPath(route);
    if (canonical !== here) {
      history.replaceState(null, "", canonical);
    }
    show(route);
  };

  const offNav = bus.on("nav:route", (cmd) => {
    const path = buildPath(cmd.route);
    if (cmd.replace === true) {
      history.replaceState(null, "", path);
    } else {
      history.pushState(null, "", path);
    }
    show(parseRoute(path));
  });
  window.addEventListener("popstate", showLocation);
  showLocation();

  return () => {
    shown++;
    offNav();
    window.removeEventListener("popstate", showLocation);
  };
}
