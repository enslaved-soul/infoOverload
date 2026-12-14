import type { Props } from "@infooverload/core";

/**
 * What autocapture records. `true` turns everything on.
 *  - pageviews: a page_view on load and on every route change of a single-page app (history.pushState,
 *    replaceState, back/forward, hash changes).
 *  - clicks: element_clicked for links, buttons and anything with data-io-event.
 *  - forms: form_submitted (which form, never what was typed).
 */
export type AutocaptureOptions = boolean | { pageviews?: boolean; clicks?: boolean; forms?: boolean };

export interface Recorder {
  page(name: string, props?: Props): void;
  track(name: string, props: Props): void;
}

const CLICKABLE = "a, button, [role=button], [role=link], input[type=submit], input[type=button], summary, [data-io-event]";
const IGNORE = "[data-io-ignore]";
const MAX_TEXT = 100;

/**
 * Starts autocapture and returns a function that stops it. Privacy first: no input values or typed text are ever
 * read, password fields are skipped, links lose their query string and fragment (they often carry tokens), and
 * anything inside an element with data-io-ignore is skipped.
 *
 * Markup can name what is recorded: `<button data-io-event="signup_clicked" data-io-prop-plan="pro">` records
 * signup_clicked with { plan: "pro" } instead of element_clicked.
 */
export function startAutocapture(rec: Recorder, options: AutocaptureOptions): () => void {
  if (!options || typeof window === "undefined" || typeof document === "undefined") return () => {};
  const o = options === true ? { pageviews: true, clicks: true, forms: true } : { pageviews: true, clicks: true, forms: true, ...options };
  const stops: (() => void)[] = [];

  if (o.pageviews) stops.push(capturePageviews(rec));
  if (o.clicks) {
    const onClick = (e: Event) => {
      const target = e.target instanceof Element ? e.target : null;
      const el = target?.closest(CLICKABLE);
      if (!el || el.closest(IGNORE) || isPassword(el)) return;
      const [name, props] = describe(el);
      rec.track(name, props);
    };
    document.addEventListener("click", onClick, true);
    stops.push(() => document.removeEventListener("click", onClick, true));
  }
  if (o.forms) {
    const onSubmit = (e: Event) => {
      const form = e.target instanceof HTMLFormElement ? e.target : null;
      if (!form || form.closest(IGNORE)) return;
      const named = form.getAttribute("data-io-event");
      rec.track(named || "form_submitted", {
        form_id: form.id || "",
        form_name: form.getAttribute("name") || "",
        form_action: pathOnly(form.getAttribute("action") || ""),
        path: location.pathname,
        ...dataProps(form),
      });
    };
    document.addEventListener("submit", onSubmit, true);
    stops.push(() => document.removeEventListener("submit", onSubmit, true));
  }
  return () => stops.forEach((s) => s());
}

/** page_view now and whenever the URL (path, query or hash) changes. */
function capturePageviews(rec: Recorder): () => void {
  let last = "";
  const check = () => {
    const now = location.pathname + location.search + location.hash;
    if (now === last) return;
    last = now;
    rec.page("page_view");
  };
  check();
  // Single-page apps change the URL with the History API, which fires no event: wrap it.
  const { pushState, replaceState } = history;
  const wrappedPush = function (this: History, ...args: Parameters<History["pushState"]>) {
    pushState.apply(this, args);
    check();
  };
  const wrappedReplace = function (this: History, ...args: Parameters<History["replaceState"]>) {
    replaceState.apply(this, args);
    check();
  };
  history.pushState = wrappedPush;
  history.replaceState = wrappedReplace;
  window.addEventListener("popstate", check);
  window.addEventListener("hashchange", check);
  return () => {
    // Only undo our own wrapper: if a router wrapped it again since, leave theirs in place.
    if (history.pushState === wrappedPush) history.pushState = pushState;
    if (history.replaceState === wrappedReplace) history.replaceState = replaceState;
    window.removeEventListener("popstate", check);
    window.removeEventListener("hashchange", check);
  };
}

function describe(el: Element): [string, Props] {
  const props: Props = {
    element_tag: el.tagName.toLowerCase(),
    element_text: visibleText(el),
    element_id: el.id || "",
    path: location.pathname,
  };
  const href = el instanceof HTMLAnchorElement ? el.getAttribute("href") : null;
  if (href) props.element_href = pathOnly(href);
  const named = el.getAttribute("data-io-event");
  return [named || "element_clicked", { ...props, ...dataProps(el) }];
}

/** The element's label: its own text, or an aria-label / value of a button-like input. Never form data. */
function visibleText(el: Element): string {
  let t = "";
  if (el instanceof HTMLInputElement) t = el.type === "submit" || el.type === "button" ? el.value : "";
  else t = el.getAttribute("aria-label") || (el.textContent ?? "");
  t = t.replace(/\s+/g, " ").trim();
  return t.length > MAX_TEXT ? t.slice(0, MAX_TEXT - 1) + "…" : t;
}

/** data-io-prop-<name>="value" attributes become properties: data-io-prop-plan="pro" → { plan: "pro" }. */
function dataProps(el: Element): Props {
  const out: Props = {};
  for (const a of Array.from(el.attributes)) {
    if (a.name.startsWith("data-io-prop-") && a.name.length > 13) out[a.name.slice(13).replace(/-/g, "_")] = a.value;
  }
  return out;
}

function isPassword(el: Element): boolean {
  return el instanceof HTMLInputElement && el.type === "password";
}

/** A link without its query string and fragment, which often carry tokens or personal data. */
function pathOnly(href: string): string {
  const cut = href.search(/[?#]/);
  return cut === -1 ? href : href.slice(0, cut);
}
