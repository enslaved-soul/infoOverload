# Product guide

What each part of infoOverload does and how it computes its numbers. For the HTTP interface behind every screen, see the [Query API](query-api.md).

- [Data model](#data-model)
- [Reports](#reports)
- [Ask AI](#ask-ai)
- [People and cohorts](#people-and-cohorts)
- [Companies and other groups](#companies-and-other-groups)
- [Dashboards, sharing and alerts](#dashboards-sharing-and-alerts)
- [Managing data](#managing-data)
- [Accounts, roles and security](#accounts-roles-and-security)
- [Control panel](#control-panel)

## Data model

**Projects and keys.** A project is an isolated dataset with its own time zone and settings. SDKs send with a *write key* (send-only, safe to ship in an app). Scripts read with a *read key* (query-only). Both are managed in **Settings → API keys**, and a revoked key stops working within about 10 seconds.

**Events.** `track(name, props)` records an event; `props` is free-form JSON. Every event also carries:
- `event_id`: unique, used for deduplication;
- `anon_id`: a random id per device or browser;
- `user_id`: set after `identify`;
- `session_id`;
- platform, app version, OS version and device model.

**People and identity stitching.** A person is their `user_id` if they have one, otherwise their `anon_id`. When `identify(userId)` is called on a device, a ClickHouse materialized view records that the device's `anon_id` belongs to that user, and every report resolves events through those links. A visitor who browses anonymously and then signs up therefore counts as one person, and a funnel across sign-up works. Unique users, funnels, retention, active users and cohorts all count people this way.

**Person properties.** `identify(userId, traits)` and `setUserProperties(props)` describe a person with keys you choose (`{ plan: "pro", company: "Acme", seats: 12 }`); `null` clears a key. The latest value of each key is kept per person, and every report can filter or break down by it as `user.<key>`. Nothing is predefined: the dashboard lists whatever keys your app has sent.

**Groups.** `group(type, key, traits)` puts the current user in an account such as a company, team or workspace (`group("company", "acme", { name: "Acme Inc", plan: "enterprise" })`). Every later event from that device carries the user's groups in a `groups` field, so reports can count companies instead of people. See [Companies and other groups](#companies-and-other-groups).

**Time zones.** Each project has one (Settings → Project settings; UTC by default). Days, weeks and hours in every report, alert, digest and date picker start at that zone's midnight, whatever the viewer's own time zone. Half-hour offsets and daylight-saving changes are handled.

**Traffic sources.** The web SDK adds the landing page's `utm_source`, `utm_medium`, `utm_campaign`, `utm_term` and `utm_content` tags, and its `referring_domain`, to every event in that session. It also adds `initial_utm_*` and `initial_referring_domain` (the device's first visit ever) to every event. `init({ attribution: false })` turns this off. The React Native, iOS and Android SDKs does the same from deep links; see [its docs](../sdk-react-native/README.md#deep-links-and-traffic-sources).

**Autocapture** (web SDK, off by default). `init({ autocapture: true })` records events without calling `track()`:
- `page_view` on load and on every client-side route change (History API and hash changes), for single-page apps;
- `element_clicked` on links, buttons and anything marked `data-io-event`, with the element's text, tag and id, the link target and the page path;
- `form_submitted` with the form's id, name and action.

It never records what people type: field values aren't read, password fields are skipped, and query strings and fragments are dropped from links. Mark an element (or a whole region) `data-io-ignore` to leave it out. Name the event yourself with `data-io-event="add_to_cart"` and add properties with `data-io-prop-plan="pro"`. Each kind can be switched off on its own: `autocapture: { clicks: false }`. Details are in [the web SDK docs](../sdk-web/README.md#autocapture).

## Reports

Definitions follow Mixpanel and Amplitude, so the numbers mean what product teams expect. Every report can be filtered and broken down by event properties, person properties, platform or cohort, and exported to CSV.

| Report | What it answers |
|---|---|
| **Trends** | Up to five metrics per chart: event counts, unique people, events per person, sessions, or the sum, average, median and percentiles of a numeric property. Combine metrics with formulas (`B / A * 100`), compare with the previous period, and rank every value of a breakdown (which video is watched most, which page drives sign-ups). |
| **Funnels** | People who completed steps in order within a time window. Shows drop-off per step, time between steps (median and p90), conversion over time, exclusion steps, and the people behind each number. |
| **Funnel correlation** | What converters did differently: see below. |
| **Retention** | People grouped by the first time they did something, and the share who came back in each following day, week or month. |
| **Active users** | DAU, rolling WAU and MAU, stickiness (DAU/MAU) and new users, with your own definition of "active". |
| **Flows** | The most common paths after (or before) an event, within a session or a day, drawn as paths. |
| **Lifecycle** | Whether growth comes from new people or from keeping existing ones: new, returning, resurrected and dormant per period, and the quick ratio. |
| **Frequency** | How many days (or times) people did something in a range: how often your core users really come back. |
| **Sessions and sources** | Session count and length, bounce rate, entry and exit pages, and traffic by source. |
| **A/B tests** | Conversion per variant with 95% confidence intervals, lift against the control, and a significance test. It's a fixed-horizon test: checking repeatedly while a test runs makes a false "win" more likely. |

**Overview** is a starter board that needs no setup (any event counts as activity): active-user KPIs with change against the previous period, DAU/WAU/MAU, new users, stickiness, top events, people by platform and new-user retention.

**Funnel correlation.** Pick two steps of a funnel and **Compare**. People who went on from the first step to the second are compared with those who didn't, on two things:
- the other events they did in between (until converting, or the end of the window);
- the properties of the step they started from, plus platform and app version.

Each row shows the conversion rate with and without the event or value, their ratio (how many times more likely converting was), and whether the difference is significant (two-proportion z-test, p < 0.05). Only values at least 10 people (and 1%) had are compared, and it looks at single events and values, not combinations. It shows association, not cause.

**Ranges.** Ranges in the dashboard are presets (today, yesterday, last 7 or 30 days, 3 or 6 months) or custom: the last N hours, days, weeks or months; between two dates; or since a date. A range covers at most two years. Charts group by minute, hour, day, week or month.

## Ask AI

Ask a question in plain language ("which traffic source brings the most sign-ups?") and get charts with a short written answer. A follow-up ("break that down by plan") builds on the previous answer, and **Open in Insights** loads any chart into the report builder to check or adjust it.

**How it works.**
- The model never queries the database. It calls tools that look up the project's event and property names and run the same reports Insights runs: trends, funnels, retention, active users, lifecycle, frequency, sessions, flows and A/B tests.
- The server runs each report as the person asking: read-only, scoped to their project, with the usual memory and time limits. It shows each chart as it finishes.
- The server validates every tool call and sends mistakes back for the model to correct. A question is capped at 6 reports and 16 tool calls.
- Event names and property values are passed to the model as data, never as instructions, and no tool can change anything.

**Saving.** Editors and above can keep what an answer found:
- **Save** on any chart adds it to a dashboard.
- **Save answer to a dashboard** adds the answer's charts and its text, as a text card.
- **Asking the AI to save** ("save this to a Churn dashboard", "keep the people who dropped off at checkout as a cohort", "note that the campaign started on 1 December"): the AI offers it as a card with **Save** and **Dismiss**, and nothing is saved until you click.
  - The server checks every offer first: chart titles must come from the conversation, cohort definitions must be valid (the card shows the cohort's current size), and note dates must be real.
  - Saving uses your own permissions; viewers get no offers.
  - The AI can't save, change or delete anything itself, so text in your data that tries to instruct it can at most produce an offer you can dismiss.

Text cards also show on shared dashboard links, and digests skip them.

**Connections** (Ask AI → Connections). A connection is a provider, a model and an API key, used for everyone in the installation and billed to that key:

| Provider | |
|---|---|
| Anthropic | Claude models through the Messages API (`claude-opus-5-5` by default, or `claude-sonnet-5-5` and `claude-haiku-5-5` for lower cost). Prompt caching cuts the cost of follow-ups, and on models that support it a declined request is retried on a fallback model. |
| OpenAI-compatible | Any chat-completions endpoint: OpenAI, Google Gemini, OpenRouter, Groq, Mistral, Azure OpenAI, or a local model through Ollama or vLLM (which needs `AI_ALLOW_PRIVATE_ENDPOINTS=1` on the server). |

Who manages connections: owners and admins, and members an admin allows (**Can manage AI** on the Team page).

How keys are protected:
- They're encrypted at rest (AES-256-GCM, with a key derived from `SECRETS_KEY` or `ADMIN_SECRET`).
- They're never returned to the browser. The dashboard shows only a hint such as `sk-ant-…9f3c`, and the activity log records changes with that hint.
- Changing a connection's provider or endpoint requires entering the key again, so a saved key can't be redirected to another server.
- Custom endpoints must be public HTTPS addresses unless the server operator allows private ones.

**What the provider receives:**
- the question and earlier questions in the conversation;
- the project's event names, descriptions and person-property names with a few example values;
- the reports' results, summarised.

Turn off **Share report numbers with the model** and it only chooses and runs reports: the numbers stay on the server, and the answer describes the charts instead. API keys, accounts and raw events are never sent.

**Who can ask:** anyone signed in with access to the project, up to 60 questions per hour each. The public demo can't ask, so it never spends your key. Each question is recorded with its token usage (not its text), and the Connections tab shows usage per connection for the last 30 days.

## People and cohorts

**People.** Search anyone and open their profile: properties, first and last seen, linked devices, sessions and every event. Click any funnel step to see who reached it or dropped off there.

**Cohorts** are groups defined by behaviour or properties, such as "bought twice in 60 days", "active this month but not this week", "on the pro plan", or "dropped off at checkout". They're evaluated at query time, so membership is always current, and every report can filter by them. You can save a cohort straight from a funnel's drop-off list.

## Companies and other groups

For B2B products the question is often about accounts, not people: how many companies are active this week, which ones stopped using a feature, whether an enterprise customer's team is still onboarding. Groups answer those.

**Sending.** After sign-in, call `group("company", companyId, traits)` in any SDK (the type is your choice: `company`, `team`, `workspace`...). The SDK remembers it, and every later event carries `groups: { company: "acme" }`. A user can be in one group of each type, up to 5 types; calling `group` again with a new key replaces the old one, `removeGroup(type)` takes them out, and `reset()` on logout clears all groups. Traits (`name`, `plan`, `seats`...) work like person properties: the latest value of each key is kept per group, and `null` clears one. Types are lowercase letters, digits and `_`; keys are up to 200 bytes. Server-side SDKs and `POST /v1/batch` can send `groups` on any event directly.

**Counting groups.** In Insights, **Count → Companies** (shown once a group type has data) makes the report count companies instead of people. Unique users become unique companies, "per user" becomes per company, a funnel is complete when anyone in the company did each step in order, retention follows companies, and active users becomes daily, weekly and monthly active companies. Lifecycle, frequency and A/B tests count companies the same way. Events without a company don't count. Saved reports and dashboards keep this setting, and Ask AI can use it too ("weekly active companies by plan").

**Group properties** appear in every filter and breakdown as `group.company` (the key itself) and `group.company.<trait>` (for example `group.company.plan`). They work whether the report counts people or companies. One report can use the traits of one group type.

**Companies page.** The page is named after the first group type (**Companies**, **Workspaces**). It lists every group with its name, people, events and last activity, searchable, and each group opens a profile: its properties, top events, and the people in it with links to their profiles. **Explore in Insights** opens a report filtered to that group.

A report that counts companies can't also use cohorts, person properties (`user.*`) or a single person's filter, because those describe people. Events belong to the groups the SDK knew when they were sent: calling `group()` doesn't move a user's earlier events into the company.

## Dashboards, sharing and alerts

**Dashboards.** Save any report from Insights (or a chart or answer from Ask AI) to a board. Answers become text cards.

**Chart notes.** Mark a date ("v2.3 shipped", "spring campaign") with **+ Add note** under any time chart (editors). Notes appear as a dashed line on every time chart in the project, including dashboards and share links.

**Share links** (Dashboards → **Share**, editors). A read-only link shows one dashboard to anyone who has it, without signing in. Viewers can change the time range but can only run that dashboard's saved cards: the server runs each card by its id, so the link can't be turned into other queries. Only a SHA-256 hash of the token is stored. The link works until it's revoked and records when it was last opened.

**Digests** (project admins). These send each card's headline number, with the change against the previous period, by email, to Slack or to any webhook, daily or weekly at an hour in the project's time zone.

**Alerts** (project admins). An alert watches an event's count, or its distinct people, each hour or day. It fires when the value crosses a threshold, or moves by a percentage against the usual value. The usual value is the same hour on each of the previous 7 days, or the previous 7 days' average. Each window is checked once it closes (plus 5 minutes for late events). The alert notifies when it starts firing and when it resolves, not on every check.

**Where alerts and digests go.** A webhook, a list of email addresses, or both. Emails go only to people with an enabled account on this installation (at most 10 per alert or digest), so an alert can't be pointed at an outside address. Email needs an SMTP server; see [Self-hosting](self-hosting.md#email).

Slack incoming webhooks work as they are (as do Mattermost and Google Chat); anything else receives the same JSON with an `alert` object. **Send test** posts one now, and each alert keeps its last 100 messages.

Webhook URLs for alerts and digests must be public `https` addresses. The server refuses loopback, private, link-local (including cloud metadata) and other internal addresses, checks the address it actually connects to, and doesn't follow redirects. `ALERT_WEBHOOK_ALLOW_PRIVATE=1` lifts this for a receiver on your own network. URLs are stored as secrets and shown only by host.

## Managing data

**Event definitions** (Events page, editors). The Events page lists every event with its volume, people, platforms and properties (type, coverage, example values). From there you can:
- add descriptions;
- hide test or junk events from the pickers (their data stays);
- merge a misspelled or renamed event into another (`Sign Up` into `signup`). Every report then reads the old name as the new one, past events included, and unmerging restores it. Merges can't chain or loop.

**Import** (Settings → Import past events, project admins). Upload history with no age limit, up to 200 MB per file. Accepted formats:
- newline-delimited JSON, in the SDK format or a Mixpanel export;
- a JSON array;
- CSV with `event` and `time` columns plus `user_id` and/or `anon_id`. Other columns become properties: numbers and booleans are typed, and values with leading zeros stay text.

**Check file** validates without storing anything and lists the rows it can't use. Events whose id is already stored are skipped, and rows without an id get one derived from their content, so importing the same file twice is idempotent.

**Project settings** (project admins).

| Setting | |
|---|---|
| Time zone | See [Data model](#data-model). |
| Keep data for N days | Deletes older events once a day. It deletes data, so it needs **Can delete data**. |
| Pause ingestion | The gateway keeps answering `202`, so SDKs don't queue events to resend, but drops them. |
| Blocked events | Names dropped on arrival (`X-Events-Blocked` in the response). |

Ingestion rules reach the gateway within about 10 seconds.

**Bulk deletion** (Settings → Delete data). This deletes all of a project's events, a date range, some events, or some events within a range. It's restricted to owners, and to admins an owner has granted **Can delete data** on the Team page. Preview what matches, then confirm by typing the project name.

It runs in the background, one at a time per project, and resumes if the service restarts. Event names merged into a chosen one are included. Identity links and person properties are rebuilt from the remaining events, so reports, People and cohorts stay consistent. Events that arrive after the deletion starts, including late ones from offline devices, are kept. Deletions are ClickHouse mutations that rewrite every affected part, so a range deletion on a very large project can take a while. While identity links are being rebuilt, people whose only links were in the deleted range briefly count as separate devices.

**Deleting one person** (privacy requests, project admins). **Delete this person's data** on a profile removes their events, linked device ids and properties, and records it in the activity log.

## Accounts, roles and security

People sign in with an email and password. The first account (the owner) is created in the dashboard with the setup code `ADMIN_PASSWORD`, or at start with `ADMIN_EMAIL`. After that, owners and admins invite people from **Team**. An invite is a one-time link (valid 7 days), and the invited person chooses their own password. With [email set up](self-hosting.md#email), the link is emailed to them; otherwise the inviter copies it and passes it on (the link is always shown, so it can be resent by hand).

| Role | Can |
|---|---|
| Owner | Everything, in every project, including managing other owners. There is always at least one. |
| Admin | Everything in every project, and the team, except changing owners. |
| Member | Only the projects they are added to, with a role in each: |
| · project viewer | Read reports, dashboards, cohorts and people |
| · project editor | Also save and change dashboards, cohorts, notes, definitions and share links |
| · project admin | Also manage the project's settings, API keys, alerts, digests and import |

Security:
- **Passwords** are hashed with argon2id (19 MiB, 2 passes).
- **Sign-in** takes the same time whether or not the email exists, waits after a wrong password, and is limited to 10 attempts per minute per IP.
- **Sessions** are random tokens in `HttpOnly`, `SameSite=Lax` cookies (`Secure` over HTTPS). Only their SHA-256 hash is stored, so the database holds nothing usable.
- **Ending sessions:** sessions last 14 days. Sign-out, **Sign out everywhere**, a password change or reset, or an admin disabling the account ends them immediately.
- **CSRF:** every state-changing request from the dashboard must carry `X-Requested-With`.
- **Password resets** are one-time links (valid 24 hours). An admin can create one from **Team**, and with email set up people can ask for one themselves with **Forgot your password?** on the sign-in page. That form answers the same way, in the same time, whether or not the address has an account, sends at most 3 links per account per hour, and shares the sign-in rate limit. Using a link signs out the person's other sessions.
- **Activity log:** **Team** shows sign-ins and failed attempts, invites, role and access changes, key and project changes, and data deletions.
- **Public demo:** a separate signed, read-only pass for one project. Every write and admin endpoint refuses it.

## Control panel

For owners and admins, one page shows how the installation is doing:
- events stored and per hour;
- disk free (on every ClickHouse replica in a cluster);
- ClickHouse, replica and Postgres health;
- backup status;
- email: the SMTP server, messages sent and waiting, and failures, with **Send me a test email**;
- table sizes and usage per project;
- alerts, digests, share links and deletions, including failing ones;
- the day's report latency (median, p95, and the 10 slowest queries with their SQL).

Settings here apply without a restart and default to the environment:
- memory per report;
- report time limit (5–110 s);
- the oldest event the SDKs may send;
- switches for alerts, digests and the public demo.

Maintenance actions:
- compact people data (`OPTIMIZE … FINAL` on identity links and person properties);
- build the event-id index for older data;
- for owners, stop a running ClickHouse mutation.

Every change is recorded in the activity log.
