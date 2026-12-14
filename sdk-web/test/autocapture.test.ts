// @vitest-environment happy-dom
import { afterEach, describe, expect, it } from "vitest";
import { startAutocapture, type Recorder } from "../src/autocapture";
import type { Props } from "@infooverload/core";

function recorder() {
  const events: { name: string; props: Props }[] = [];
  const rec: Recorder = {
    page: (name, props = {}) => events.push({ name, props }),
    track: (name, props) => events.push({ name, props }),
  };
  return { rec, events };
}

let stop: () => void = () => {};
afterEach(() => {
  stop();
  document.body.innerHTML = "";
  history.replaceState(null, "", "/");
});

describe("autocapture", () => {
  it("records a page view on start and on every route change, once per URL", () => {
    const { rec, events } = recorder();
    stop = startAutocapture(rec, true);
    history.pushState(null, "", "/pricing");
    history.pushState(null, "", "/pricing"); // same URL: no new page view
    history.replaceState(null, "", "/pricing?plan=pro");
    window.dispatchEvent(new Event("popstate"));
    expect(events.map((e) => e.name)).toEqual(["page_view", "page_view", "page_view"]);
  });

  it("records clicks on links and buttons without query strings, and named events from markup", () => {
    const { rec, events } = recorder();
    stop = startAutocapture(rec, { pageviews: false });
    document.body.innerHTML = `
      <a id="docs" href="/docs?token=secret#part"><span>Read the docs</span></a>
      <button data-io-event="signup_clicked" data-io-prop-plan="pro">Sign up</button>
      <div>plain text</div>`;
    (document.querySelector("#docs span") as HTMLElement).click();
    (document.querySelector("button") as HTMLElement).click();
    (document.querySelector("div") as HTMLElement).click();
    expect(events).toHaveLength(2);
    expect(events[0]).toMatchObject({ name: "element_clicked", props: { element_tag: "a", element_text: "Read the docs", element_id: "docs", element_href: "/docs" } });
    expect(events[1]).toMatchObject({ name: "signup_clicked", props: { element_tag: "button", element_text: "Sign up", plan: "pro" } });
  });

  it("never records typed values, password fields or ignored areas", () => {
    const { rec, events } = recorder();
    stop = startAutocapture(rec, { pageviews: false });
    document.body.innerHTML = `
      <form id="login" name="login" action="/session?next=/x"><input name="email" value="ada@example.com"><input type="password" value="hunter2"><input type="submit" value="Sign in"></form>
      <div data-io-ignore><button>Private</button></div>`;
    (document.querySelector("input[type=password]") as HTMLElement).click();
    (document.querySelector("[data-io-ignore] button") as HTMLElement).click();
    (document.querySelector("input[type=submit]") as HTMLElement).click(); // clicking submit also submits the form
    const dump = JSON.stringify(events);
    expect(dump).not.toContain("ada@example.com");
    expect(dump).not.toContain("hunter2");
    expect(dump).not.toContain("Private");
    expect(events.map((e) => e.name)).toEqual(["element_clicked", "form_submitted"]);
    expect(events[0]!.props.element_text).toBe("Sign in"); // a submit button's label is its value
    expect(events[1]!.props).toMatchObject({ form_id: "login", form_name: "login", form_action: "/session" });
  });

  it("stops listening and restores the History API", () => {
    const { rec, events } = recorder();
    const original = history.pushState;
    stop = startAutocapture(rec, true);
    expect(history.pushState).not.toBe(original);
    stop();
    stop = () => {};
    expect(history.pushState).toBe(original);
    document.body.innerHTML = `<button>Later</button>`;
    (document.querySelector("button") as HTMLElement).click();
    history.pushState(null, "", "/after");
    expect(events.map((e) => e.name)).toEqual(["page_view"]);
  });
});
