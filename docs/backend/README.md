# Current backend guide

This describes implemented behavior. For setup, architecture, migrations, and
commands, use the [project README](../../README.md). Models, handlers, services,
SQL constraints, and tests are the authoritative executable contracts; update
this guide alongside intentional contract changes. No OpenAPI generator exists.

## HTTP contracts

All feature routes are under `/api/v1` and require an Auth0 bearer token;
`/health` is public. Strict decoding rejects unknown fields, multiple JSON
values, and bodies over 1 MiB. Resource IDs are positive BIGINT integers.

| Method | Path | Result |
| --- | --- | --- |
| GET | `/health` | Server status, HTTP 200 |
| GET | `/api/v1/me` | Current local user, HTTP 200 |
| PATCH | `/api/v1/me` | Change own `display_name`, HTTP 200 |
| PUT / DELETE | `/api/v1/me/avatar` | Upload (multipart `photo`) / remove own profile photo, HTTP 200 |
| POST | `/api/v1/trips` | Create an owned trip, HTTP 201 |
| GET | `/api/v1/trips` | List trips the caller owns or has joined, HTTP 200 |
| GET / PUT / DELETE | `/api/v1/trips/{tripID}` | Read / replace / delete according to the caller's role |
| GET | `/api/v1/trips/{tripID}/members` | List all participants, including the owner |
| POST / GET | `/api/v1/trips/{tripID}/invitations` | Create or list invitations as owner |
| DELETE | `/api/v1/trips/{tripID}/invitations/{invitationID}` | Revoke an invitation as owner |
| GET | `/api/v1/invitations` | Pending invitations for the caller's verified email |
| GET | `/api/v1/me/travel-companions` | Up to 200 people (with an email) who share any trip with the caller, most recent shared trip first |
| POST | `/api/v1/invitations/{invitationID}/accept` | Accept by ID, HTTP 200 with participant |
| POST | `/api/v1/invitations/{invitationID}/decline` | Decline by ID, HTTP 204 |
| POST | `/api/v1/invitations/accept` | Legacy token acceptance using a verified matching email |
| GET / POST / PATCH | `/api/v1/trips/{tripID}/join-link` | Owner reads, creates or resets (201), or changes the role of the trip's join code; 503 while `JOIN_LINK_SECRET` is blank |
| POST | `/api/v1/join/preview` | Public. Trip preview for a join code in the body |
| POST | `/api/v1/join` | Join with a code in the body, HTTP 200 with participant |
| PUT / DELETE | `/api/v1/trips/{tripID}/members/{userID}` | Change a role or remove/leave a trip |
| POST | `/api/v1/trips/{tripID}/transfer-ownership` | Transfer ownership to an existing member |
| POST | `/api/v1/trips/{tripID}/activities` | Create scheduled activity, HTTP 201 |
| GET | `/api/v1/trips/{tripID}/activities` | List activities in schedule order |
| GET | `/api/v1/trips/{tripID}/activities/conflicts` | List remaining overlapping activity pairs as any participant |
| GET | `/api/v1/trips/{tripID}/activities/overlaps?starts_at=...&ends_at=...&exclude_id=...` | Check a proposed interval against up to 10 saved activities; `exclude_id` is optional |
| GET / PUT / DELETE | `/api/v1/trips/{tripID}/activities/{activityID}` | Read / replace / delete an activity within that trip |
| GET | `/api/v1/places/search?q=...` | Submit-only OSM place search, at most 10 results; use `scope=destination` for cities and countries |
| POST | `/api/v1/places/resolve` | Refresh and save an OSM object reference such as `{"provider_place_id":"N123"}` |
| GET | `/api/v1/places/{placeID}` | Read a normalized saved place |
| GET | `/api/v1/expense-currencies` | Supported currency codes and decimal precision |
| POST / GET | `/api/v1/trips/{tripID}/expenses` | Create / list planned or covered costs |
| GET / PUT / DELETE | `/api/v1/trips/{tripID}/expenses/{expenseID}` | Read / replace / soft-delete an expense |
| POST / GET | `/api/v1/trips/{tripID}/settlements` | Record / list repayments made outside the app |
| GET / PUT / DELETE | `/api/v1/trips/{tripID}/settlements/{settlementID}` | Read / replace / soft-delete a repayment |
| GET | `/api/v1/trips/{tripID}/expense-ledger` | Activity costs, contributions, loans, receipts, and direct debts |
| POST / GET | `/api/v1/trips/{tripID}/expense_payments` | Record / list business contributions (GET/PUT/DELETE by ID also supported) |
| POST / GET | `/api/v1/trips/{tripID}/expense_loans` | Record / list cash loans (GET/PUT/DELETE by ID also supported) |
| POST / GET | `/api/v1/trips/{tripID}/personal-expenses` | Create / list the caller's own private expenses |
| GET / PUT / DELETE | `/api/v1/trips/{tripID}/personal-expenses/{recordID}` | Read / replace / soft-delete the caller's own private expense |
| GET | `/api/v1/trips/{tripID}/fund` | Trip fund: holder, money given, used and returned |
| POST | `/api/v1/trips/{tripID}/fund/contributions` | Record money a member gave the holder, HTTP 201 |
| PUT / DELETE | `/api/v1/trips/{tripID}/fund/contributions/{recordID}` | Correct / soft-delete money given |
| POST | `/api/v1/trips/{tripID}/fund/returns` | Record money given back to a member |
| GET | `/api/v1/trips/{tripID}/balances` | Spending totals, balances, suggested repayments, and historical identities |
| POST / GET | `/api/v1/trips/{tripID}/prep-tasks` | Create a Prep task, HTTP 201 / list all of a trip's tasks |
| PUT / DELETE | `/api/v1/trips/{tripID}/prep-tasks/{taskID}` | Edit / delete a task |
| PUT | `/api/v1/trips/{tripID}/prep-tasks/{taskID}/assignee` | Assign or unassign a one-person task, HTTP 204 |
| PUT / DELETE | `/api/v1/trips/{tripID}/prep-tasks/{taskID}/claim` | Claim an open task / drop your own unfinished task, HTTP 204 |
| PUT / DELETE | `/api/v1/trips/{tripID}/prep-tasks/{taskID}/completion` | Tick or finish / untick or reopen, HTTP 204 |

Successful reads/replacements and place resolution return 200; trip, activity,
and invitation creation return 201 with `Location`; deletion returns 204 without
a body. Errors use `{"error":"message"}`:
400 invalid input, 401 missing/invalid authentication, 403 insufficient role
for an accessible trip, 404 missing/hidden resource, 409 conflicting state,
429 place rate limit, 503 unavailable provider, and safe 500 for unexpected
errors. Do not expose SQL errors, tokens, or provider payloads.

Lists return arrays, including `[]`. Trip, activity, conflict, and owner invitation
lists use `limit`/`offset`; member, received invitation, and Prep task
lists currently return all matching records without pagination. Shared pagination
defaults to 50 with a 1-100 limit and nonnegative offset. Trips sort by newest
ID; activities by start instant then ID; conflicts by overlap start then IDs.
Authorization filtering precedes pagination.

## Identity and authorization

Auth0 owns passwords, signup, verification, and recovery. The API verifies token
signature, issuer, audience, expiry, and a nonempty bounded subject with the
maintained Auth0 middleware. A subject maps uniquely to one local user; email
is profile data, never the identity key. `/me` returns ID, nullable email,
`email_verified`, display name, nullable `avatar_url`, and audit timestamps,
never `auth_subject`. Tokens and passwords are never stored or logged.

`PATCH /me` takes `display_name` (trimmed, 1–200 characters). Once a user sets a
name this way, sign-in no longer replaces it with the token's name. A token name
that is just the user's email is never saved (Auth0 sends one for email sign-ups),
so the name stays blank and clients show their fallback, never the address.
`PUT /me/avatar` accepts one multipart field, `photo`: a JPEG, PNG, GIF or WebP
of at most 5 MB, checked by its content rather than its declared type. The API
uploads it to ImageKit's `/avatars` folder with `IMAGEKIT_PRIVATE_KEY` (15-second
timeout, no redirects) and saves the returned HTTPS URL and file ID. Upload returns
503 while the key is blank or when ImageKit fails; the provider's response is never
returned. `DELETE /me/avatar` clears the photo. After a replace or removal, the API
deletes the old ImageKit file, and it deletes a new upload that could not be saved.
Deletion is best effort: cleanup has at most two seconds and reserves 250 ms
before the request deadline for the response; it is skipped when no time remains.
A failure leaves an unused file and is logged without provider payloads.

Profile claims are optional in API access tokens. After JWT validation, a token
with `openid` scope and no email claim uses the configured issuer's `/userinfo`
endpoint with that same access token. The returned `sub` must exactly match the
validated subject before any email/verification data is persisted. The request
has a five-second timeout, a 64 KiB response limit, and never follows redirects.
Invalid/mismatched identity returns 401; a profile-provider failure returns a
safe, recoverable 503 without changing the local user.

Auth0 rate-limits `/userinfo` per user and every page load gets a new access
token, so profiles are cached per subject in a bounded 256-entry cache until the
token expires (at most 15 minutes), and concurrent lookups for one subject share a
single request. Only a hash of the access token is retained. An unverified cached
profile is refetched for a new token. If a refresh fails with a provider error or
rate limit, the last known profile is used instead of a 503. Tokens without
`openid` retain the existing optional-profile behavior. Unverified emails stay
unverified. After following an account-verification email, sign out and sign in
again for fresh tokens and profile data before accepting an invitation. No Auth0
Management API secret or custom token-claim Action is required for this lookup.
Each request writes the local user only when email, verification, or a nonblank
name changed, so renaming in Auth0 shows after the next sign-in; a token without a
name keeps the saved one.

`trips.owner_user_id` is the sole owner record. `trip_members` contains editor,
member, or viewer roles. Reuse the memberships authorizer in feature services.

| Action | Owner | Editor | Member | Viewer |
| --- | --- | --- | --- | --- |
| Read trip, activities, conflicts, participants | Yes | Yes | Yes | Yes |
| Edit trip or create/replace/delete activities | Yes | Yes | No | No |
| Read expenses, repayments, and balances | Yes | Yes | Yes | Yes |
| Plan shared costs / record business payments | Yes | Yes | No | No |
| Record own covered purchases, lending, or received repayments | Yes | Yes | Yes | No |
| Replace/delete financial records | All | All | Own covered costs/lending and received repayments | No |
| Create, read, replace, or delete private expenses | Own only | Own only | Own only | Own only |
| Read Prep tasks | Yes | Yes | Yes | Yes |
| Add, edit, delete, or assign Prep tasks | Yes | Yes | No | No |
| Claim, tick, or finish own Prep tasks | Yes | Yes | Yes | No |
| Reopen a finished one-person Prep task | All | All | Own | No |
| Invite, revoke, change roles, remove others | Yes | No | No | No |
| Transfer ownership or delete trip | Yes | No | No | No |
| Leave trip | Transfer first | Yes | Yes | Yes |

Trip-scoped endpoints return 404 to nonparticipants, including lists under a
hidden trip. Establish visibility before returning 403 for insufficient role.
Owner/creator identities come from request context, not JSON. Trips deleted by
owners cascade to their activities, memberships, invitations, expenses, shares,
settlements, private expenses, and Prep tasks through foreign keys. Trip deletion rechecks ownership under a
trip lock. Removing a participant preserves historical authorship and financial
records, but immediately removes their access.

## Memberships and invitations

- Normalize invitation emails by trimming/lowercasing and validate the role.
  Inviting an existing participant returns 409. Creating a replacement revokes
  the prior active invite for that trip/email in the same transaction.
- Tokens contain 32 cryptographically random bytes encoded URL-safely. Persist
  only SHA-256 hashes; return raw tokens once on creation. Expiry is seven days.
  Hashes are unique; a partial unique index permits only one active invitation
  per trip/email, excluding declined records. Email delivery remains future work.
- The recipient inbox matches the authenticated user's normalized verified email,
  including invitations created before signup. Missing/unverified email returns
  403. Only pending, unexpired, unrevoked, undeclined invitations appear, newest
  first. Each summary contains `id`, `trip_id`, `trip_name`, `destination`,
  `start_date`, `end_date`, `role`, `inviter_name`, and `expires_at`; no itinerary
  or recipient email is exposed before joining. `inviter_name` is the inviter's
  display name, or empty when that is blank (never taken from their email).
- Accept/decline by positive invitation ID without a request body. Both require
  the verified matching email and recheck terminal state and expiry during the
  write. Unavailable or unrelated IDs return the same generic 404. Accept returns
  the participant; decline returns 204 and grants no membership. Owner history
  includes nullable `declined_at`, supports `limit`/`offset` pagination (default
  50, maximum 100), newest first. `status=pending` filters before pagination,
  and a fresh invite can follow a decline.
- Legacy acceptance still uses `{"token":"..."}` in the POST body, never an API
  URL query, sharing the same acceptance transaction and verified-email checks.
- Accepted invites replay only for the same user with an existing membership.
  Unaccepted invites must be unexpired, unrevoked, and undeclined; invalid tokens
  return a generic 400 without disclosing which condition failed.
- Migration 00009 adds decline history. Its rollback converts declined records
  to revoked before restoring the older active-invitation uniqueness rule.
- Join links (migration 00026, table `trip_join_links`) are a shareable QR/URL
  code that grants `editor`, `member` or `viewer` to whoever opens it signed in
  with a verified email. One unrevoked code per trip (partial unique index).
  The code is `base64url(HMAC-SHA256(JOIN_LINK_SECRET, nonce))`: 43 characters,
  derived from a random 32-byte nonce. The table stores only the nonce and the
  code's SHA-256 (used for lookup), so a copy of the database opens no trip and
  the owner can still be shown the same QR again. Only the owner can read it, it
  expires after seven days, and creating a code revokes the previous one, which
  is how reset works. There is no separate turn-off: reset and let it expire.
  `PATCH` changes the role and keeps the code. An expired code reads as 404 and a
  new one can replace it. `JOIN_LINK_SECRET` is optional (at least 32 characters;
  while blank, owners get 503 and nobody can make or read a code, but existing
  codes still preview and join, checked by hash only). Changing it kills every
  code made under the old value: preview and join also check the code against
  the secret, so this is how a leaked secret is shut off. Owners then reset.
- Codes travel only in request bodies, never API paths, because the request log
  records paths. `POST /join/preview` is the only unauthenticated route in
  `/api/v1`; any unknown, expired or revoked code returns the same 404. It returns
  `trip_id`, `trip_name`, `destination`, `start_date`, `end_date`, `time_zone`, `inviter_name`
  (the owner's display name, or "The trip owner" when blank, never an email),
  `traveler_count`, `role` and `expires_at`. It has no per-IP limit: behind the
  web proxy every caller shares one address, and codes are unguessable.
- `POST /join` requires a verified email (403 otherwise). It is idempotent: an
  owner or existing member gets their participant back with their role unchanged.
  Joining closes a pending email invitation for the caller's address in the same
  transaction. Trip row, then link row, are locked like invitation acceptance.
- Transfer uses `{"user_id":123}` and requires an existing member. One
  transaction updates the trip owner, removes the new owner's member row, and
  makes the previous owner an editor. Owners must transfer before leaving.
- Trip, activity, and Prep writes, role changes, member removal, and invitation
  revocation lock the trip and recheck the caller's authority in the write transaction.
- Keep state changes and durable uniqueness checks transactional, including
  concurrent invitations, acceptance, and ownership changes.

## Trips and scheduling

Trip writes require `name` (trimmed, at most 200 characters) and a resolved
`destination_place_id` for a city, region or country. The service derives destination and
IANA zone from the place. Inclusive `start_date`/`end_date` use `YYYY-MM-DD`;
same-day trips are valid. `starts_at`/`ends_at` are optional as a pair of ordered
RFC3339 instants with an explicit offset or Z. If exact times and dates are both
supplied, their local dates must match. Timestamp-only requests remain supported;
a date-only replacement with null/omitted times clears precise restrictions.

Example date-only trip input (resolve a real local destination ID first):

```json
{"name":"Cebu weekend","destination_place_id":123,"start_date":"2026-10-01","end_date":"2026-10-03"}
```

Activities require a trimmed title up to 200 characters and ordered, nonzero exact
start/end instants; notes default to empty and allow up to 10,000 characters. Nullable
`place_id` attaches an existing normalized place. The API derives each activity's
zone from the current trip; client `time_zone` does not override it. Instants
are persisted as TIMESTAMPTZ and returned in UTC with IANA zone metadata.

- For date-only trips, both activity endpoint dates in the trip zone must fall
  within the trip dates. Midnight crossing is valid when both endpoints fit.
- For precise trips, the complete activity interval must fit inside the exact
  trip interval. See [Schedule conflicts](#schedule-conflicts) for overlaps.
- A trip edit that excludes an existing activity returns 409 transactionally,
  naming the earliest such activity and its local date. The body also has the
  proposed `time_zone`, `activities` (`id`, `title`, `starts_at`, `ends_at`) listing
  every excluded activity, and `busy` with the remaining activities' intervals.
  Resend the PUT with each excluded activity in either `move_activities`
  (`id`, new `starts_at`; its length is kept unless an `ends_at` after it is sent) or `delete_activity_ids` to resolve
  them and save the trip in one transaction. If one is missing, or a move does not
  fit the new window, nothing changes and the 409 repeats. An ID in both lists
  returns 400. Listed activities that already fit are left as they are. Moves
  increment `version`. Linked expenses and Prep tasks survive either way.
  Changing the trip zone updates saved activity zone metadata while preserving
  their UTC instants; date-only boundaries are checked in the new trip zone.
- Activity responses include immutable `created_by_user_id`, derived from the
  authenticated creator and retained through edits, member removal, and transfer.
  POST/PUT never accepts creator or audit fields. PUT replaces the original
  fields; omitted or null category/checklist additions preserve saved values.
- Activity responses include `version`, which each successful PUT increments.
  PUT requires the `version` the editor read: a missing one returns 400 and a
  stale one returns 409 without changing the activity. An idempotent retry of
  a completed save replays its response.
- No separate day or manual-order API exists. Days derive from start instants
  in the trip zone. Activity lists optionally accept an ordered pair of
  `start_from`/`start_before` UTC instants with an exclusive upper bound.

Example activity input:

```json
{"title":"Breakfast","starts_at":"2026-10-01T01:00:00Z","ends_at":"2026-10-01T02:00:00Z","notes":"Near the hotel","place_id":null,"category":"Eating","checklist":[{"text":"Reserve a table","done":true}]}
```

Activities expose a `category` string and ordered `checklist` array of
`{text, done}` items through existing create, update, and read routes. Presets
are Rest, Sleeping, Eating, Travel, and Activity; custom per-entry labels are
also accepted, without a category library. Categories and item text are trimmed
and must contain 1–100 and 1–200 characters respectively; lists allow at most
50 items. Duplicate item text is allowed. Items have no independent time/place.

Missing/null additions on creation default to `Activity` and `[]`; existing
rows receive those defaults in migration `00008`. Missing/null additions on
PUT preserve saved values atomically, while explicit `[]` clears a checklist.
Responses always contain a category string and checklist array. Completion is
shared and follows existing owner/editor write permissions. Checklist edits
save with the whole form; concurrent edits remain last-write-wins.

## Schedule conflicts

Creating an activity, or changing one's times, never saves over another activity.
Touching endpoints do not overlap. Overnight stays (at least 12 hours, ending on another
local day) are exempt: they never conflict, move, or appear in the lists below. Edits that
keep the times always save, even on an activity that already overlaps. Trip edits and
templates do not apply this rule, so overlaps can still exist.

A refused save writes nothing and returns 409 with the moves that make room. The saved
activity keeps its time; each conflicting one starts when the previous ends, keeps its
length, and free gaps absorb the push:

```json
{"error":"conflict: ...","schedule_conflicts":[{"id":5,"title":"Museum","version":2,"starts_at":"2026-10-01T01:30:00Z","ends_at":"2026-10-01T02:30:00Z","new_starts_at":"2026-10-01T02:00:00Z","new_ends_at":"2026-10-01T03:00:00Z"}],"no_room":null}
```

`no_room` names the first activity that would start on another day, newly run past
midnight, or leave the trip; the save then needs another time. To accept, send the same
request again with `move_activities: [{"id":5,"version":2,"starts_at":"..."}]` (at most
100). The moves and the save commit together and raise each moved activity's version by one. A
stale version, a deleted activity, or a remaining overlap returns a fresh 409.

`GET .../conflicts` returns each remaining overlapping pair once with ascending IDs and
UTC overlap endpoints:

```json
[{"activity_ids":[1,2],"overlap_starts_at":"2026-10-01T01:30:00Z","overlap_ends_at":"2026-10-01T02:00:00Z"}]
```

The proposed-interval `overlaps` endpoint returns at most 10 saved activities,
with optional `exclude_id` for editing. Register static conflict/overlap routes
before `/{activityID}`. There is no group-specific filtering.

## Prep tasks

Prep tasks are trip-level and separate from the activity `checklist`. A task's
`kind` is `one_person` or `everyone`. Titles are trimmed and
must contain 1 to 200 characters. Viewers can read the list, but do not take part:
they are not counted, cannot claim or tick, and cannot be assigned.

```json
{"id":1,"trip_id":2,"created_by_user_id":3,"title":"Renew passport","kind":"everyone",
 "activity":{"id":8,"title":"Airport transfer","starts_at":"2026-10-01T02:00:00Z"},
 "date":"2026-10-02","due_date":"2026-09-15","assignee":null,"completed_at":null,"ready_user_ids":[3],"waiting_user_ids":[4,5],
 "created_at":"2026-10-01T01:00:00Z","updated_at":"2026-10-01T01:00:00Z"}
```

Create takes `{title, kind, assignee_user_id?, activity_id?, date?, due_date?}`; edit replaces
`{title, activity_id, date, due_date}`, where a missing or null value clears it, plus an
optional `kind`: omitted keeps it, and a different kind starts the task over with
no assignee, completion or ticks; assign takes
`{user_id}`, where null unassigns. `activity_id` and `date` are independent and
optional. The activity must be on the same trip, or the request returns 400, and
deleting it clears the link and keeps the task. `date` is `YYYY-MM-DD` and must be
one of the trip's days, or the request returns 400. Trip edits don't check it, so a
saved date can end up outside a trip that moved; it still shows, an edit can keep it
unchanged, and any new date must fit the trip. `due_date` is an optional `YYYY-MM-DD`
deadline; any valid date is accepted, inside the trip or not, and the API stores it
without computing an overdue state. An `everyone` task always has a null
`assignee` and `completed_at`. A `one_person` task's `assignee` is
`{user_id, display_name, email}` and its ready and waiting lists are empty.

Everyone-task ticks are per person: `/completion` only ever changes the caller's
own. A one-person task is finished only by its assignee, so an editor who wants
to finish it assigns it to themselves first. The assignee, an owner, or an editor
can reopen it. Repeating a tick, finish, reopen, or your own claim succeeds
without changing anything. A state that has moved on returns 409: a claim on a
taken task, a drop or finish of someone else's, or an assignment to a finished
task, which must be reopened first. Claiming or assigning an `everyone` task, or
assigning someone who is a viewer or not on the trip, returns 400.

Counts and assignees are computed on read from the owner and non-viewer members,
so leaving, removal, role changes, and ownership transfer write nothing to Prep
tables. A tick is retained while its author is away and counts again if they
return. An unfinished task whose assignee left or became a viewer reads as open
with a null `assignee` and can be claimed; it is theirs again if they return
first. A finished task keeps its assignee's identity after they leave. Writes are
single conditional statements, so concurrent claims have one winner and the
others get 409. Edits are last-write-wins.

Create accepts an optional `Idempotency-Key` (1-128 bytes, no surrounding
spaces). A retry with the same key and body returns the first task with HTTP 200;
the same key with a different body returns 409. Requests without a key behave as
before. Clients reuse one key for every retry of a single submission.

Expenses can belong to a task (see
[Expenses linked to Prep tasks](#expenses-linked-to-prep-tasks)). Changing a
task's activity moves its live expenses to that activity in the same
transaction, advancing their versions so edits made from the old state fail as
stale; amounts, shares, and payments are unchanged. Deleting a task detaches its
expenses and advances their versions; the expenses keep their ledger records,
activity, payments, reimbursements, and the task's last title.
The preserved title also lets an unpaid whole-trip expense remain editable
after its task is deleted.
Task updates and deletion lock the trip before tasks and expenses, matching
expense and activity saves so concurrent edits cannot take those locks in reverse.

## Expenses and repayments

Money is signed 64-bit integer minor units in PostgreSQL/Go and **decimal integer
strings in JSON**, including balances and transfer suggestions. Never convert
money to JavaScript numbers or combine currencies. `/expense-currencies` returns
`[{"code":"PHP","decimals":2}, ...]`. Supported codes are PHP, USD, EUR, GBP,
JPY, SGD, THB, VND, IDR, MYR, AUD, CAD, CNY, HKD, KRW, TWD, CHF. JPY/VND/KRW
have zero decimal places; the remaining supported codes have two. Metadata uses
[SIX ISO 4217 List One](https://www.six-group.com/en/products-services/financial-information/market-reference-data/data-standards.html).

An expense creation body is:

```json
{"description":"Hotel","currency":"PHP","amount_minor":"101","incurred_on":"2026-09-01","payer_user_id":1,"split_mode":"equal","shares":[{"user_id":1},{"user_id":2}]}
```

`equal` divides across unique selected users, assigning leftover minor units by
ascending user ID. Omit share amounts for equal input. `exact` requires each
share's `amount_minor` string; nonnegative shares must total the positive expense.
Zero shares are retained. Select 1–1000 users; descriptions contain 1–200 characters.
Dates use `YYYY-MM-DD` (years 0001–9999), independently of trip dates.

Repayment bodies contain `currency`, positive `amount_minor`, `paid_on`, and
distinct `from_user_id` / `to_user_id`. They only record money already sent;
legacy unallocated overpayments can reverse balances; linked repayments cannot
exceed the selected debt. There is no payment provider.

Both resource responses include `id`, `trip_id`, server-derived
`created_by_user_id`, `version`, UTC audit timestamps, and `people` identities
(`user_id`, `display_name`, nullable `email`). Expenses additionally return exact
shares and their split mode. Creator/payer identity never grants rights beyond
the caller's current role. Members manage their own covered purchases/lending
and repayments they received; owners/editors manage all records.

Creation requires an `Idempotency-Key` of 1–128 bytes without surrounding
whitespace, scoped by trip, creator, and resource type. Canonical normalized
requests are hashed. New creation returns 201/Location; matching retries return
200 with the current representation of the same resource. Changed payloads or
deleted resources return 409. Keys/hashes remain reserved on soft-deleted rows.
Do not generate a new key to retry an uncertain save.

Replacement requires the previously read positive `version` in the body;
deletion requires `?version=N`. Both increment the version. Stale mutations
return 409; missing/invalid versions return 400. Deletion returns 204 and removes
the record from calculations, while retaining its internal tombstone.

New expense parties must be current participants, viewers included (they owe
their share; editors record their payments). Replacements may retain their existing former payer/sharers, and editors
can record a member payment for a former sharer's own retained share. Repayments accept current participants or users
referenced in this trip's financial history, including soft-deleted records.
Remaining authorized travelers can record former travelers' repayments.

Ledger writes lock the trip and current membership rows, then recheck roles,
participants, versions, and aggregate limits in the transaction. Expenses and
shares commit together; failures or overflow roll back. Membership deletion and
role updates wait on those membership locks; ownership transfer and trip deletion
serialize through the trip lock.

Lists use shared `limit`/`offset`, optional `currency`, and date descending then ID
descending order. `/balances` uses the entire live ledger in a consistent read
snapshot. It returns `people` and `currencies`, each with `currency`,
`total_spent_minor`, `balances` (`user_id`, signed `amount_minor`) and
`suggested_transfers` (`from_user_id`, `to_user_id`, positive `amount_minor`).
Positive balances are receivables, negative balances debts. Repayments add to the
sender and subtract from the recipient. Each currency remains zero-sum.
Suggestions greedily match debtors/creditors by ascending user ID; they can
simplify indirect debts and never create ledger entries.

### Activity costs, contributions, and loans

Migration `00011` separates planned costs from business payments. Existing
expenses are backfilled as fully paid purchases with their exact saved shares;
old repayments retain their original movement and remain unallocated. Their
balances stay unchanged. New planned costs provide `activity_id`, description,
currency, total `amount_minor`, `incurred_on`, `amount_basis` (`group` or
`per_person`), split mode and shares, and omit or zero `payer_user_id`.
Owners and editors may omit `activity_id` to plan a cost that stands alone, and
set it with a later `PUT`. Once a cost is on an activity, a `PUT` without
`activity_id` returns 400, so a client can't unlink it by accident.
Per-person costs require equal, whole minor-unit shares. Responses additionally
include `activity_id`, `activity_name`, `activity_category`, and `amount_basis`.
Costs and loans keep the linked activity's last title and category after it is
deleted. JSON money remains integer strings. All selected activities must belong
to the same trip.

### Expenses linked to Prep tasks

An expense may carry `prep_task_id`. It is set only when the expense is created
and must name a task on the same trip, or the request returns 400. The server
takes the expense's activity from the task: a different `activity_id` returns
400, and a task without an activity makes an unpaid whole-trip cost, which needs
no activity or payer. A task can have several expenses; each appears once in the
ledger and under its activity. Later writes that omit `prep_task_id` keep the
link, and naming a different task returns 400. Responses include `prep_task_id`
and `prep_task_name`, the task's current title; after the task is deleted only
`prep_task_name` remains. Task-linked costs follow the same owner/editor rules
as activity planned costs.

### Estimates

Migration `00032` adds `currency` to every trip: the one new costs start in, set
from the destination's time zone on create and update (PHP when that currency is
unsupported). Each cost still carries its own.

Migration `00028` adds `expenses.estimate`. Costs brought in from a template
start as estimates: no payer, split equally across the trip's travelers (the
owner and every non-viewer member). `POST /expenses` accepts `"estimate": true`
for the same kind of cost; the server then sets the shares itself. It returns 400
with a payer, a planned coverer or an exact split, and in an activity's
`expense_changes`. On `PUT`, `"estimate": true` replaces an estimate whole, its
activity and task included, and keeps the flag; it returns 400 once the cost is
no longer an estimate. Whenever someone joins, leaves, changes
role or ownership moves, every estimate on the trip is re-split in the same
transaction; a per-person estimate keeps what each person pays, so its total
follows the headcount. Editing an estimate or recording a payment toward it
clears the flag for good and freezes its split; a `PUT` that changes only its
activity, or sends `"estimate": true`, keeps both. Expense records carry
`"estimate": true` while the flag is set (the field is left out otherwise), and
`"from_template": true` when the cost was copied from the trip's template.
Opening a join link again adds nobody and re-splits nothing. A re-split that
would push a currency's planned total past the supported range is refused, so
the membership change fails with 400 and nothing changes.

`GET /trips/{tripID}/expense-ledger` returns a consistent snapshot containing
`expenses`, `payments`, `loans`, `settlements`, `reversed_settlements`, historical `people`, and direct
`debts`. Each debt identifies its `payment_id` or `loan_id`, activity, description,
currency, borrower (`from_user_id`), creditor (`to_user_id`), and outstanding
`amount_minor`. Zero debts remain available for receipt history. Negative
amounts after corrections identify credits requiring review.

`/trips/{tripID}/expense_payments` and `/expense_loans` support the same
POST/GET and GET/PUT/DELETE-by-ID conventions, pagination, version checks,
idempotency headers, and soft deletion as existing resources. Payment bodies
contain `expense_id`, `payer_user_id`, currency, positive amount, `paid_on`, and
optional `allocations` (`user_id`, `amount_minor`). Without allocations the
server covers the payer first and apportions the rest proportionally, with
rounding remainder assigned in ascending user ID order. Coverage cannot exceed
uncovered shares and must exactly equal the payment. Contributions remain
unchanged when cost shares change; paid-cost currencies cannot change.

Loan bodies contain activity, description, currency, amount, `paid_on`, lender
`from_user_id`, and borrower `to_user_id`. Loans add debt but no purchase spending.
A covered purchase uses the expense endpoint with the current member as payer;
the cost and full contribution commit together. Legacy fully paid purchase
bodies remain supported for existing clients. Members cannot record another
person as payer/lender. Owners/editors manage shared planning and business
payments; viewers only read.

Repayments add exactly one `payment_id` or `loan_id`, match its currency and
people, and cannot exceed that source's outstanding debt. Only its recipient
may record a new linked repayment. Owners/editors may correct existing receipts.
There is no submission queue.
An editor may associate an existing unallocated repayment through versioned PUT
without duplicating the movement. Unallocated legacy repayments permit the old
trip-level overpayment behavior; new linked repayments do not. Former travelers
remain valid recipients/borrowers for retained debts.

Deleting an expense soft-deletes its business payments and reverses linked
reimbursement receipts in the same transaction, including for paid or partially
paid costs. These movements stop contributing to active balances. Receipt audit
history records the deleting actor and reason "Expense deleted"; original records
and historical authorship remain stored. Only owners/editors may delete expenses
with active business payments, including member-created covered costs. Permission
and version checks still apply.
Deleting individual business payments or loans with repayments still requires
reversing those repayments first. Correct business payments and receipts by reversing them and
recording the correction. Activity deletion clears the live activity ID while
preserving its last title and all financial records. Membership changes never
recalculate historical shares. `/balances.total_spent_minor` now sums business
payments; a planned unpaid cost creates no member debt or spending. Legacy
repayment movements and simplified trip balances remain supported.

Migration `00012` adds optional `planned_coverer_user_id` and
`planned_cover_amount_minor` to cost input/output. Supply both or neither. The
coverer belongs to the trip and the amount is positive and no greater than the
cost total. Planning alone creates no payment or debt. On `POST /expenses`, an
owner/editor may set `record_planned_payment: true` to record that planned amount
as a business payment in the same transaction. This requires a planned coverer,
amount, and no `payer_user_id`; it is not accepted on updates. Repeating the
request with the same idempotency key returns the same expense and payment.
Edits with existing payments cannot reduce the cost below the amount already
paid to the business. Lower traveler shares can still produce credits. The
payment recorded when a cost is created with `payer_user_id` shrinks to a lowered
amount and covers the new shares, unless repayments are linked to it. Raising the
amount keeps that payment, leaving room for other people's payments, unless its
split charges someone beyond their new share; then it covers the payer first and
spreads the rest over what other payments leave uncovered.

Only the recipient may create a linked repayment receipt, even when another
actor is owner/editor. Recipients and owners/editors may update/reverse an existing
receipt; PUT and DELETE require `correction_reason` (1–500 characters; DELETE uses
a query parameter). Linked source, currency and people are immutable. Existing
unallocated historical receipts may still be associated by editors; newly created
unallocated receipts cannot be used by a different editor to bypass recipient
confirmation.

Receipt creation, correction, association and reversal append actor, timestamp,
reason and before/after snapshots transactionally. `GET
/trips/{tripID}/settlements/{recordID}/history` is participant-readable, includes
reversed receipts, and returns an ordered array with `id`, `actor_user_id`, `action`,
`reason`, `before`, `after`, and `created_at`. Historical receipts have no invented
audit events. Receipt audit entries follow the trip's normal deletion lifecycle.

The web presents activity-based cost setup and payment tracking. New loan and
covered-food UI entry are deferred; existing records and API compatibility remain.
No payment provider, receipt attachments, percentage splits, guests, or exchange
rates are implemented.

### Private personal expenses

Migration `00017` adds `personal_expenses`: spending a traveler already paid for
themselves. Records have no payer, shares, payments, or debts. Only their creator
can list, read, replace, or delete them. Anyone else on the trip, including its
owner and editors, gets the same 404 as for a missing record; ownership transfer
and role changes never grant access. Viewers manage their own private expenses
but still cannot write shared costs, payments, or loans. Leaving the trip hides a
person's own records; they are readable again if the person rejoins.

```json
{"description":"Coffee","currency":"PHP","amount_minor":"18000","incurred_on":"2026-10-01","activity_id":8}
```

Responses add `id`, `trip_id`, server-owned `created_by_user_id`, `activity_name`,
`activity_category`, `version`, and UTC audit timestamps. Description, currency,
amount, and date follow the expense rules, and unknown fields such as a creator,
payer, or shares return 400. The optional activity must belong to the trip.
`activity_name` and `activity_category` follow edits to the activity and keep the
last title and category after the activity is deleted or the link is cleared,
until another activity is chosen.

Creation requires an `Idempotency-Key` scoped by trip and creator; retries,
versions, conflicts, and soft deletion work as for expenses. Lists use
`limit`/`offset`, optional `currency`, and date descending then ID descending
order, after filtering to the caller. Private expenses never appear in the ledger,
balances, people, payment status, receipt history, activities, or Prep, and
existing shared records are never reclassified as private.

### Trip fund

Migration `00033` adds the trip fund: money members give ahead to one holder,
who then pays businesses from it. It is not a shared pot. A member's money only
ever pays that member's own shares, and only in the fund's currency: that of the
money left, or the trip's when the fund is empty. A new destination can change
the trip's currency while money is still held.

`GET /trips/{tripID}/fund` is readable by every trip participant:

```json
{"currency":"PHP","holder_user_id":3,"people":[],"contributions":[
  {"id":1,"member_user_id":4,"holder_user_id":3,"currency":"PHP","amount_minor":"310000","used_minor":"120000",
   "returned_minor":"0","given_on":"2026-11-10","expense_ids":[8,9],"version":1}]}
```

The owner or editor who records the first money becomes the holder. Only the
holder may write while any money is left; `holder_user_id` is 0 once none is
left, and any owner or editor may start again. The holder cannot give to their
own fund. Money left is `amount_minor - used_minor - returned_minor`. Unused
money never appears in the ledger, balances or debts.

`POST /fund/contributions` and `PUT /fund/contributions/{recordID}` take
`member_user_id`, `amount_minor`, `given_on`, `expense_ids`, and `version` on
PUT. Empty `expense_ids` means any group expense; otherwise the money pays only
those expenses. Responses list only live expenses the member still shares, so
money set aside for a deleted expense stays in the fund for any group expense.
An amount cannot go below what was used or returned, and a contribution can be
deleted only while none of it was (409). `POST /fund/returns` takes
`member_user_id`, `amount_minor` (at most that member's money left) and
`returned_on`. Both POST endpoints require an `Idempotency-Key`. Every write but
DELETE (204) returns the whole fund.

`POST /expense_payments` and `/payment-preview` accept `from_fund: true` when
the caller and the payer are both the holder. After the usual allocation, each
other member's part is covered from their own usable money, oldest first, as a
settlement to the holder carrying `fund_contribution_id`. What is not covered
stays a normal debt to the holder. The preview adds `fund`, one
`user_id`/`used_minor`/`owes_minor` entry per other member in the payment.

Fund settlements cannot be corrected or reversed on their own (409). Deleting
the business payment, or its expense, reverses them and puts the money back.
Ordinary repayments linked to that payment must still be reversed first. It is
refused (409) when someone else, or another currency, is in the fund by then, or
when the payer no longer manages the trip.

Removing or leaving with money left, and removing or demoting a holder who still
holds any, returns 409 "Return the trip fund money first". The down migration
refuses to run while contributions exist.

### Activity expense planning and payment screens

Migration `00013_activity_plan_requests.sql` adds request replay for activity
saves. Activity POST/PUT accept optional `expense_changes`: expense input fields
plus `id` and `version` for an existing cost. New costs omit both. Changes require
an `Idempotency-Key` (maximum 128 bytes). The activity and all costs commit in one
transaction; invalid shares, stale cost versions, or forbidden participants roll
everything back. Retry the same key/payload for the same saved result. A changed
payload or removed saved activity with that key returns 409. Costs in a batch
must belong to that activity; planning cannot create business payments.

`GET /trips/{tripID}/expenses/{recordID}/payment-status` returns the cost,
business paid/remaining totals, historical people, payments, receipts, and
per-member share, paid, remaining business amount, reimbursements, receivables
and credits. All trip participants can read this summary.

Editors may POST a normal business-payment input to the same cost's
`/payment-preview` endpoint. It returns allocations, own covered amount,
reimbursements and resulting payment status without writing a payment. Optional
`member_user_id` pins the payment to that member's remaining business share; it
must equal the payer, and the amount cannot spill into anyone else's share.
Omit it for a reservation/advance with own-share-first proportional allocation.

Editors may POST an expense input with its current version to `/cost-preview`
for before/after payment statuses. The preview uses the actual save rules in a
transaction that is rolled back, including adjusting a linked purchase payment.
Other recorded payments stay unchanged; excess coverage becomes a credit requiring
correction. Both preview endpoints enforce the same current
roles, participant, currency, amount and version rules as the corresponding write.

## Trip templates

A template is a frozen, people-free copy of a trip's plan, owned by the user who
saved it (`internal/templates`). Editors and owners `POST
/trips/{tripID}/templates` with `name` (≤200 bytes, the trip-name limit), optional `description` (≤500)
and optional `cover`: one of `temple`, `coast`, `market`, `terraces`, `peaks`,
`river`, `pines`, `city`, `desert`, `snow`, `countryside`, `hills` (migration
`00029`), else 400. Templates without one return `cover: null` and clients
suggest a drawing;
viewers get 403, outsiders 404. Later trip edits or deletion never change it
(`source_trip_id` becomes null).

`visibility` is `private` (the default) or `public`; only the trip's owner may
save `public` (editors get 403). Optional `keep` limits the save to the trip
items the caller reviewed: `activity_ids`, `prep_ids`, `expense_ids` and
`checklist` (activity ID → the checklist texts to keep). Anything not named,
including items added after the review, is left out. A cost needs its activity
or prep task kept too; prep tied to an activity left out stays, unlinked.
Without `keep` the whole trip is saved. Owners and editors
`GET /trips/{tripID}/templates/preview` for `time_zone`, `day_count`,
`group_size`, a `fingerprint` and the `content` a save would keep, where each
activity, prep task and cost carries its trip `id` for `keep`. A save with
`keep` must send that preview's `fingerprint` (400 without it); if the trip
changed since, so that a fresh preview would differ, it returns 409 and the
caller checks again. A place's timestamps don't count: they change whenever
anyone picks that place. Saved content never carries those IDs.

A template can be up to 3660 days long; saving a longer trip returns 400.

Content keeps relative time in the trip zone: `day_count`, and per activity its
`day` (1 = first trip day), local `start_time`, `duration_minutes`, title,
category, place snapshot and checklist texts. Prep tasks keep title, kind,
`activity_ref`, `day_offset` and `due_offset` (the deadline, counted like
`day_offset`). Costs are non-deleted shared `expenses` linked
to an activity or prep task: description, currency, `amount_minor`,
`amount_basis`; a per-person cost keeps one person's part (the expense total
divided by its shares). `group_size` counts the owner and non-viewer members at save time. Notes, people,
assignees, completion, payers, shares, payments, loans and personal expenses are
never copied.

`GET /templates` lists the caller's own templates (`scope=mine`, the default)
or every public one (`scope=discover`), newest first. Optional `q` matches the
destination or name (case-insensitive substring, ≤200 characters) and `days` is
`short` (1–3), `medium` (4–6) or `long` (7+); filters apply before paging.
List items leave out `content`. `GET /templates/{templateID}` and `POST
/templates/{templateID}/trips` (`start_date`, optional `name`,
`bring_costs`) serve the author and, for public
templates, anyone signed in; PATCH and DELETE serve only the author. Others
get 404. Every template carries `author` (`display_name`, `avatar_url`),
`is_mine` for the caller, and `cost_each`: per currency, one person's share of
the costs (group amounts divided by `group_size`, rounded down, in minor
units). PATCH replaces name, description and cover; leaving out `cover` clears it.
PATCH keeps `visibility` when it is empty and `private` stops sharing (trips
already made from the template stay). PATCH cannot start sharing: `public` on a
private template returns 409, so sharing always goes through saving from the
trip. PATCH with `keep` returns 400. Using a template creates a new
date-only trip owned by the caller with `source_template_id` set, named `name`
(trimmed, ≤200 bytes) or else the template's name, activities at the same local
times in the template zone, and unassigned prep tasks. With `bring_costs: true`
each template cost becomes an unpaid estimate (see below) linked to its copied
activity or prep task and dated on that day, else the start date; otherwise no
expenses are created.

## Focused verification

Use service tests for validation, permission rules, and interval calculations;
HTTP/auth tests for safe responses, strict decoding, and token validation;
PostgreSQL integration tests for durable behavior and concurrency. See the
README for the explicit integration mode and disposable-database requirements.

Preserve coverage for two-user isolation and role matrices; invitation expiry,
revocation, verified email, idempotency and transfer; CRUD/cascades; date-only
and precise windows; DST, midnight and zone changes; creator retention;
conflict ordering, touching endpoints, pagination and parent-trip isolation;
Prep task roles, read-time counts, leaving and returning, and concurrent claims;
task-linked expenses, retried task creation, task moves and task deletion;
private-expense isolation for every role, membership loss, and exclusion from
every shared response.
Use fake HTTP providers for [places](06-places-and-maps.md), not live services.

## Future proposals and history

Track shared proposals in GitHub Issues and revalidate them against current
code before implementation. Groups, templates, realtime collaboration,
offline sync, and notifications remain future work. Local checks/CI exist;
production deployment, readiness, observability, and recovery remain proposals.

Optional copies under `docs/plans/` and `docs/archive/` are ignored local notes
and are absent from fresh checkouts. They are not current implementation rules
or authorization to build features.
