# icsd v1 Technical Specification

[Tiếng Việt](technical-spec.vi.md) · [OpenAPI 3.1](openapi.yaml) · [Format conformance](format-conformance.md)

icsd is a self-hosted service that accepts calendar data from authenticated producers and publishes iCalendar subscription feeds. UTHCalendar is the first integration. All producers use the same contract. The current phase defines which API inputs icsd accepts and what ICS it produces.

## Research priorities

| Order | Focus | Completion criteria |
| --- | --- | --- |
| 1 | API input and canonical model | Specify JSON shapes, accepted iCalendar values and parameters, and validation errors. Examples cover accepted and rejected inputs, including the distinction between `400` and `422`. |
| 2 | ICS output | Pair accepted inputs with expected ICS bytes. Verify UTF-8, CRLF, folding, escaping, timezone semantics, recurrence and empty feeds against the RFC profile and an independent parser. Verify subscription behavior separately on supported clients. |
| Later | Implementation algorithms | Evaluate recurrence validation, snapshot reconciliation, feed generation, transaction boundaries, locking and indexes after the input and output contract is settled. Benchmark before selecting drivers, connection pool sizes and performance limits. |

HTTP behavior, identity and atomicity are contract requirements where they affect producers or subscribers. The storage layout and algorithms are implementation choices.

## Scope and responsibilities

| Area | Requirement |
| --- | --- |
| Management | Calendar lifecycle, metadata, event CRUD, batch upsert, full snapshot synchronization, producer authentication and ownership isolation. |
| Subscription | HTTPS feeds, token rotation and revocation, conditional GET and HEAD, rate limiting and structured logging. |
| Producer | Owns user accounts and source data, schedules synchronization, controls calendar lifecycle, and stores calendar IDs and feed URLs. |
| icsd | Validates, persists and publishes submitted calendar data. The management and feed listeners run in one process. Feed requests read locally committed data. |
| Outside v1 | User accounts within icsd, dashboards, Admin API, administrative CLI, OAuth2, JWT, RBAC, CalDAV, Redis, message brokers, microservices, automatic upstream synchronization and inactivity deletion. |

## API input and canonical model

The API uses JSON envelopes with [RFC 7265 jCal](https://www.rfc-editor.org/rfc/rfc7265.html#section-3) tuples for calendar data. The v1 profile preserves repeated properties, typed values, parameter lists, and nested components. Producer authorization and resource metadata live outside the tuples.

| Resource | Canonical data |
| --- | --- |
| Calendar | Server-managed ID, producer ID, immutable producer-scoped `external_id`, token hash, revision and timestamps. |
| Calendar metadata | `properties` holds VCALENDAR property tuples. `timezones` holds VTIMEZONE components. Both default to empty arrays. |
| Event | Server-managed ID and version metadata. A VEVENT tuple carries the producer-supplied UID, optional RECURRENCE-ID and other calendar data. |
| Feed | A derived representation of calendar metadata and all committed events, with validators tied to the published bytes. |

A component is `[name, properties, children]`. A property is `[name, parameters, valueType, ...values]`. Names use lowercase ASCII. Parameter values are strings or arrays of strings as defined by the parameter. `VALUE` is derived from the type and emitted when required, including REFRESH-INTERVAL and properties with no default value type, such as SOURCE and CONFERENCE. GEO and PERIOD use jCal structured values. RECUR uses an object with typed rule parts. v1 supports `text`, `uri`, `cal-address`, `integer`, `float`, `date`, `date-time`, `duration`, `period`, `recur`, `utc-offset` and the restricted `unknown` extension type. [RFC 7265 §§3.4–3.6, 5](https://www.rfc-editor.org/rfc/rfc7265.html#section-3.4), [RFC 7986 §§5.7–5.11](https://www.rfc-editor.org/rfc/rfc7986.html#section-5.7).

```json
{
  "component": ["vevent", [
    ["uid", {}, "text", "16f35b92-a5ee-4b38-983d-119432604ccf"],
    ["dtstart", {}, "date", "2026-12-10"],
    ["dtend", {}, "date", "2026-12-11"],
    ["summary", {"language": "vi"}, "text", "Lịch thực hành"],
    ["categories", {}, "text", "Đào tạo", "Thực hành"]
  ], [
    ["valarm", [
      ["action", {}, "text", "DISPLAY"],
      ["trigger", {}, "duration", "-PT15M"],
      ["description", {}, "text", "Sắp đến giờ thực hành"]
    ], []]
  ]]
}
```

### iCalendar v1 profile

`1` means required once, `0..1` means optional once, and `0..n` allows repeated properties. The property grammar controls accepted parameters. Where the grammar allows `other-param`, the v1 profile accepts `x-*` parameters. [RFC 5545 §§3.2, 3.6–3.8](https://www.rfc-editor.org/rfc/rfc5545.html#section-3.2), [RFC 7986 §§5–6](https://www.rfc-editor.org/rfc/rfc7986.html#section-5).

| Component | Properties and cardinality | Values and constraints |
| --- | --- | --- |
| VCALENDAR | VERSION, PRODID, CALSCALE (1 each) | Server emits `2.0`, `-//icsd//EN`, `GREGORIAN`. |
| VCALENDAR | NAME, DESCRIPTION (0..n each). COLOR, SOURCE, REFRESH-INTERVAL, URL (0..1 each). | NAME and DESCRIPTION are TEXT, with distinct LANGUAGE values in each group and at most one default without LANGUAGE. COLOR is a CSS3 color name. SOURCE and URL are URI. REFRESH-INTERVAL is a positive DURATION. SOURCE may hold a public URI supplied by the producer. |
| VEVENT | UID, DTSTART, DTSTAMP (1 each) | UID is TEXT. DTSTART is DATE or DATE-TIME. DTSTAMP is server-managed UTC DATE-TIME. |
| VEVENT | DTEND or DURATION (at most one), RECURRENCE-ID, RRULE (0..1 each) | DTEND and RECURRENCE-ID are DATE or DATE-TIME. DURATION is positive. RRULE is RECUR. |
| VEVENT | SUMMARY, DESCRIPTION, LOCATION, CLASS, STATUS, TRANSP, COLOR (0..1 each) | TEXT. CLASS accepts PUBLIC, PRIVATE, CONFIDENTIAL or a valid extension token. STATUS accepts TENTATIVE, CONFIRMED or CANCELLED. TRANSP accepts OPAQUE or TRANSPARENT. COLOR is a CSS3 color name. |
| VEVENT | CREATED, LAST-MODIFIED, SEQUENCE (1 each in output) | Server-managed UTC timestamps and an integer sequence from 0 to 2147483647. |
| VEVENT | ORGANIZER, URL, GEO, PRIORITY (0..1 each) | CAL-ADDRESS, URI, paired FLOAT values, and INTEGER 0–9, respectively. |
| VEVENT | ATTENDEE, CONTACT, CATEGORIES, COMMENT, RESOURCES, RELATED-TO, ATTACH, CONFERENCE, RDATE, EXDATE (0..n each) | ATTENDEE is CAL-ADDRESS. CONTACT, COMMENT and RELATED-TO are TEXT. CATEGORIES and RESOURCES are TEXT lists. ATTACH and CONFERENCE accept URI. RDATE accepts DATE, DATE-TIME or PERIOD. EXDATE accepts DATE or DATE-TIME. |
| VTIMEZONE | TZID (1), LAST-MODIFIED and TZURL (0..1 each), at least one STANDARD or DAYLIGHT child | TZID is case-sensitive TEXT. LAST-MODIFIED is UTC DATE-TIME. TZURL is URI. |
| STANDARD/DAYLIGHT | DTSTART, TZOFFSETFROM, TZOFFSETTO (1 each). RRULE (0..1). RDATE, TZNAME, COMMENT (0..n each). | DTSTART and RDATE are local DATE-TIME without TZID. Offsets are UTC-OFFSET. RRULE is RECUR. TZNAME and COMMENT are TEXT. |
| VALARM | ACTION, TRIGGER, DESCRIPTION (1 each). DURATION and REPEAT (0..1 each and supplied together). | ACTION is DISPLAY. TRIGGER is UTC DATE-TIME or relative DURATION. A relative trigger requires the corresponding start or end. DURATION is positive and REPEAT is a positive integer. |
| VCALENDAR, VEVENT, VTIMEZONE, STANDARD/DAYLIGHT, VALARM | X-* (0..n where allowed by the grammar) | Preserve name, parameters, repetitions, type and values. |

VCALENDAR contains VEVENT and VTIMEZONE directly. VEVENT may contain multiple VALARM children. VALARM and time zone observances are leaves. For an `x-*` property with an unknown default type, use one `unknown` string to preserve its raw value or specify a supported explicit type and emit `VALUE`. Reject raw control characters in opaque values. An IANA element outside the profile returns `422 unsupported_calendar_data` if the request passes the OpenAPI schema. METHOD, REQUEST-STATUS, AUDIO and EMAIL alarms, BINARY attachments, RANGE=THISANDFUTURE, VTODO, VJOURNAL and VFREEBUSY are outside v1. RFC 7529 recurrence extensions, RFC 9073 event publishing extensions and RFC 9074 alarm extensions remain future candidates. [RFC 7265 §5](https://www.rfc-editor.org/rfc/rfc7265.html#section-5), [IANA iCalendar Registry](https://www.iana.org/assignments/icalendar), [RFC 7529](https://www.rfc-editor.org/rfc/rfc7529.html), [RFC 9073](https://www.rfc-editor.org/rfc/rfc9073.html), [RFC 9074](https://www.rfc-editor.org/rfc/rfc9074.html).

| Property | Standard parameters accepted in v1 |
| --- | --- |
| NAME, SUMMARY, DESCRIPTION, LOCATION, COMMENT, CONTACT, RESOURCES | ALTREP is a URI. LANGUAGE is a language tag. |
| CATEGORIES, TZNAME | LANGUAGE is a language tag. |
| DTSTART, DTEND, RECURRENCE-ID, RDATE, EXDATE | TZID is one string for zoned local DATE-TIME. Time zone observances use local DATE-TIME without TZID. Emit VALUE according to the type. |
| ORGANIZER | CN, DIR, SENT-BY, LANGUAGE. DIR is a URI, SENT-BY is a CAL-ADDRESS, and LANGUAGE applies to CN. |
| ATTENDEE | ORGANIZER parameters plus CUTYPE, MEMBER, ROLE, PARTSTAT, RSVP, DELEGATED-TO and DELEGATED-FROM. MEMBER and both delegation parameters are CAL-ADDRESS lists. PARTSTAT uses the VEVENT values. |
| ATTACH | FMTTYPE is a media type. URI attachments omit ENCODING. |
| RELATED-TO | RELTYPE defaults to PARENT. |
| CONFERENCE | FEATURE is a list of feature tokens. LABEL is a string. |
| TRIGGER | RELATED applies to a relative DURATION and defaults to START. END requires DTEND or DTSTART together with DURATION. An absolute DATE-TIME uses UTC. |

Each listed parameter occurs at most once, even when it has multiple values. Apply the property grammar for required VALUE and extension parameters. Participants and alarms are serialized for calendar clients to interpret. [RFC 5545 §§3.2, 3.8](https://www.rfc-editor.org/rfc/rfc5545.html#section-3.2), [RFC 7986 §§5.11, 6.2–6.3](https://www.rfc-editor.org/rfc/rfc7986.html#section-5.11).

### Time, identity and recurrence

- DATE represents an all-day calendar date. DTEND is exclusive and must follow DTSTART in the same value type. v1 also requires the same time mode and TZID, where applicable. A DATE event's DURATION uses days or weeks. With neither DTEND nor DURATION, DATE spans one day and DATE-TIME ends at DTSTART. [RFC 5545 §3.6.1](https://www.rfc-editor.org/rfc/rfc5545.html#section-3.6.1).
- DATE-TIME is UTC with `Z`, zoned local time with a TZID resolving to one VTIMEZONE, or floating time without TZID. v1 rejects fractional seconds, leap second `60` and numeric offsets in DATE-TIME. An explicit local time in a repeated DST hour uses the first occurrence. An explicit local time in a gap uses the offset before the transition. Skip nonexistent occurrences generated by RRULE. [RFC 5545 §§3.3.5, 3.3.10, 3.6.5](https://www.rfc-editor.org/rfc/rfc5545.html#section-3.3.5).
- Producers supply VTIMEZONE definitions. Calendar PATCH can add a definition or remove an unreferenced definition. Changing or removing a referenced TZID returns `422`. To migrate, add the new TZID, update affected events, then remove the unused definition. The feed uses the submitted zone definitions and icsd never dereferences TZURL.
- The producer assigns a stable, globally unique UID and keeps it through updates. A random UUID per source event is preferred. Masters and exceptions share a UID. The server enforces identity uniqueness within a calendar. Resource IDs, revision, SEQUENCE and tokens serve independent purposes. [RFC 5545 §§3.8.4.4, 3.8.4.7](https://www.rfc-editor.org/rfc/rfc5545.html#section-3.8.4.4), [RFC 7986 §5.3](https://www.rfc-editor.org/rfc/rfc7986.html#section-5.3).
- A master has identity `(uid, NULL)`. An exception adds the original RECURRENCE-ID, with its value type, time mode and TZID. It must match the master's DTSTART form and keep the same RECURRENCE-ID when moved. Identity changes require replacement through a snapshot or deletion and creation. Deleting a master through CRUD deletes its exceptions. A snapshot with an orphaned exception returns `422`.
- A master supports one Gregorian RRULE. v1 rejects duplicate values within a BY-part and BYSECOND=60. COUNT and UNTIL are mutually exclusive. UNTIL must follow the applicable type and UTC rules, and DTSTART must match the recurrence pattern. RDATE and EXDATE match the master's time mode and TZID. RDATE PERIOD is available for DATE-TIME masters. A calendar rejects conflicting PERIOD values for the same start. An exception must reference an occurrence from DTSTART ∪ RRULE ∪ RDATE, and v1 rejects an EXDATE with the same identity as an exception. Exceptions cannot contain RRULE, RDATE or EXDATE. Validation that exceeds configured limits returns `422 resource_limit`. The feed preserves recurrence rules symbolically, including unbounded rules. [RFC 5545 §§3.3.10, 3.8.4.4, 3.8.5](https://www.rfc-editor.org/rfc/rfc5545.html#section-3.3.10).
- A new VEVENT has SEQUENCE 0. A canonical content change increments that component's SEQUENCE, preserves CREATED, and sets LAST-MODIFIED and DTSTAMP to the change time. Unchanged exceptions retain their versions when the master changes. Version metadata stays unchanged on a no-op. An increment beyond the range returns `422 sequence_exhausted`. Without METHOD, DTSTAMP reflects the component's latest revision. Reusing a deleted UID may interact with versions retained by subscribers. [RFC 5545 §3.8.7](https://www.rfc-editor.org/rfc/rfc5545.html#section-3.8.7).

### Input validation

| Input | Result |
| --- | --- |
| Malformed JSON, invalid UTF-8, duplicate object keys, an unknown envelope field, or a tuple with the wrong shape | `400 invalid_request`. |
| Structurally valid tuple with an invalid value, parameter, cardinality, date range or recurrence relationship | `422 invalid_calendar_data`. |
| Data that passes the wire schema but uses a property, component or parameter outside the profile | `422 unsupported_calendar_data`. |
| Request exceeds the byte limit | `413 request_too_large`. |
| Otherwise valid calendar exceeds a configured calendar, recurrence or generated-feed limit | `422 resource_limit`. |

Apply the OpenAPI schema first. For example, a request with a `vtodo` tag where the schema requires `vevent` returns `400`. A schema-valid `valarm` with ACTION EMAIL returns `422 unsupported_calendar_data`. Validate names, property types, parameters, cardinality and nesting before rendering. Write inputs omit DTSTAMP, CREATED, LAST-MODIFIED and SEQUENCE. Producers reusing a VEVENT from GET remove those properties before sending a replacement. Each accepted value is preserved with its time mode, type and semantic meaning.

## ICS output

Use UTF-8, CRLF and line folding at 75 octets or fewer, counting the continuation whitespace and keeping UTF-8 code points intact. Escape backslashes, commas, semicolons and newlines in TEXT. Encode parameter carets, quotes and newlines using RFC 6868, then apply iCalendar parameter quoting. Other values use type-specific encoding with raw line breaks and disallowed control characters rejected. Structural markers come from validated components. URI fields are serialized without network access. Internal identifiers and credentials stay outside the ICS representation. [RFC 5545 §§3.1–3.3](https://www.rfc-editor.org/rfc/rfc5545.html#section-3.1), [RFC 6868 §3](https://www.rfc-editor.org/rfc/rfc6868.html#section-3).

For canonical comparisons and output ordering, normalize typed values, use a fixed parameter key order, and group properties by name. Preserve order within groups and in multi-value and alarm lists. Order VTIMEZONE by TZID and VEVENT by UID and recurrence identity, with the master first. Equivalent canonical content and server-managed metadata produce stable bytes for a serializer version. If a serializer upgrade changes bytes, publish the new representation with its own validator.

### Matched API input and ICS output

The all-day VEVENT input above produces the following ICS after creation at `2026-12-09T08:00:00Z` in a calendar with no metadata. Emit VERSION, PRODID and CALSCALE in the header order shown. The wire fixture uses CRLF after every line, including the last.

```ics
BEGIN:VCALENDAR
VERSION:2.0
PRODID:-//icsd//EN
CALSCALE:GREGORIAN
BEGIN:VEVENT
CATEGORIES:Đào tạo,Thực hành
CREATED:20261209T080000Z
DTEND;VALUE=DATE:20261211
DTSTAMP:20261209T080000Z
DTSTART;VALUE=DATE:20261210
LAST-MODIFIED:20261209T080000Z
SEQUENCE:0
SUMMARY;LANGUAGE=vi:Lịch thực hành
UID:16f35b92-a5ee-4b38-983d-119432604ccf
BEGIN:VALARM
ACTION:DISPLAY
DESCRIPTION:Sắp đến giờ thực hành
TRIGGER:-PT15M
END:VALARM
END:VEVENT
END:VCALENDAR
```

### Empty calendar

An empty calendar still returns `200` at the same feed URL. RFC 5545 §3.4 requires at least one component in VCALENDAR. The proposed fixture keeps any producer-supplied VTIMEZONE components. When no VEVENT or VTIMEZONE exists, add the fixed VTIMEZONE below and reserve its TZID for icsd. Validate subscription and removal of the final event on Google Calendar, Apple Calendar and Outlook before adopting the fixture as the compatibility baseline. [RFC 5545 §§3.4, 3.6.5](https://www.rfc-editor.org/rfc/rfc5545.html#section-3.4).

```ics
BEGIN:VCALENDAR
VERSION:2.0
PRODID:-//icsd//EN
CALSCALE:GREGORIAN
BEGIN:VTIMEZONE
TZID:icsd-empty
BEGIN:STANDARD
DTSTART:19700101T000000
TZOFFSETFROM:+0000
TZOFFSETTO:+0000
END:STANDARD
END:VTIMEZONE
END:VCALENDAR
```

## Management API behavior

The [OpenAPI contract](openapi.yaml) defines the 17 management and feed operations. Management routes use `/api/v1`, `application/json` for request bodies and `Cache-Control: no-store` on responses. Creates return `201` with Location. Deletes and clear return `204`.

| Operation | Behavior |
| --- | --- |
| List calendars | Paginate by ID, with a default of 50 and a maximum of 200. Exact `external_id` lookup returns at most one item and excludes cursor pagination. An opaque cursor is scoped to the producer, query and limit. Calendar membership can change between pages. |
| List events | Paginate by ID within the calendar. A cursor is scoped to producer, calendar and the revision from page one. A changed revision returns `409 stale_cursor`. |
| Calendar PATCH | Only metadata properties and timezones are writable. An included list replaces the entire list. An empty list clears it, and an omitted list preserves it. |
| Event POST and PUT | POST creates by identity and duplicate identity returns `409`. PUT replaces the producer-owned tuple at the addressed ID and preserves UID and recurrence identity. |
| Event PATCH | Each included property group replaces the whole group. An empty group removes it. An included alarm list replaces all alarms. UID, RECURRENCE-ID and server version properties are immutable through PATCH. |
| Batch upsert | Match by iCalendar identity and replace the producer-owned tuple for each supplied existing event. Create missing events and retain unlisted events. Duplicate identities within the input return `422`. Results follow input order. |
| Full snapshot | Replace the entire event set atomically. Matching identities keep resource IDs, and unchanged components keep versions. Remove missing identities. An empty array clears the event set. Check the final recurrence relationships before commit. |
| Clear and hard delete | Clear keeps calendar metadata and token, and is a no-op when already empty. Hard delete removes calendar data, events, the token hash and the feed atomically. Recreating with the same `external_id` gets a fresh calendar ID and token. |

### Revisions and lost responses

Calendar revisions start at 1 and increase once per state change, including token rotation. A no-op preserves the revision. Mutations on existing calendars require an exact `If-Calendar-Revision` at commit. Check ownership and resource existence first. An absent, malformed or stale revision returns `428`, `400` or `412`, respectively. A change beyond revision 9007199254740991 returns `409 revision_exhausted`. Successful calendar-scoped responses carry `Calendar-Revision`, except hard delete. A calendar-wide revision is shared across management routes. HTTP If-Match follows representation validators on the addressed resource. [RFC 9110 §13.1.1](https://www.rfc-editor.org/rfc/rfc9110.html#section-13.1.1), [RFC 6585 §3](https://www.rfc-editor.org/rfc/rfc6585.html#section-3).

Snapshot workers capture the immutable calendar ID and revision before reading the source. On `412`, discard the prepared snapshot. If synchronization is still needed, read a fresh revision and source snapshot. The producer uses source versions when available to discard stale source data. Concurrent writes from the same base cannot both commit a change. A worker targeting a deleted calendar returns `404`, including after recreation under a new ID.

| Lost response | Recovery |
| --- | --- |
| Create | Retry with the same external ID while the lifecycle action is still intended. On `409`, look up the calendar, verify that it belongs to the expected lifecycle, and rotate if the producer lacks the current feed URL. Coordinate with enable and disable actions for that external ID. |
| Rotate | Retry with the original revision. On `412`, fetch current state and coordinate with other writers before issuing a new rotate if needed. Persist the recovered feed URL before distributing it. |
| Other writes | Retry with the original revision. On `409` or `412`, read current state and confirm what's already applied. Refresh source data before attempting a new snapshot. |
| Delete | A `404` for the old ID confirms that the addressed resource is absent. |

Only create and rotate return `feed_url`. The server stores a token hash, so recovery uses a new rotation if a committed response containing the URL was lost.

Management errors use `application/problem+json`. Responses provide `type`, `title`, `status` and `code`, with optional detail and body errors located by JSON Pointer. Problem types use `urn:icsd:problem:<code>`. A `401` includes a Bearer challenge. A disabled but recognized producer receives `403`. Missing and cross-producer resources both return `404`. A `429` or `503` includes Retry-After. [RFC 9457](https://www.rfc-editor.org/rfc/rfc9457.html), [RFC 9110 §§11.6.1, 15.5–15.6](https://www.rfc-editor.org/rfc/rfc9110.html#section-11.6.1).

| Status | Stable problem codes |
| --- | --- |
| 400 | `invalid_request`, `invalid_cursor`, `invalid_revision` |
| 401 / 403 / 404 | `unauthorized`, `producer_disabled`, `not_found` |
| 409 | `external_id_conflict`, `event_identity_conflict`, `stale_cursor`, `revision_exhausted` |
| 412 / 428 | `revision_mismatch`, `revision_required` |
| 413 / 415 | `request_too_large`, `unsupported_media_type` |
| 422 | `invalid_calendar_data`, `unsupported_calendar_data`, `resource_limit`, `sequence_exhausted` |
| 429 / 500 / 503 | `rate_limited`, `internal_error`, `service_unavailable` |

## Feed HTTP behavior

Generate management API keys with at least 256 bits of entropy. Configure producers and SHA-256 key hashes through read-only YAML. Validate configuration at startup and resolve credentials in memory. Scope every management query by the authenticated producer. Generate feed tokens from 32 random bytes encoded as 43 canonical unpadded Base64URL characters. Hash the encoded token and store only its SHA-256 hash. Use a configured HTTPS base URL when returning feed URLs. [RFC 4648 §§3.5, 5](https://www.rfc-editor.org/rfc/rfc4648.html#section-3.5).

GET and HEAD use `/feeds/{token}.ics`. Validate the token before evaluating preconditions. Malformed, missing or revoked tokens return the same `404` with `Cache-Control: no-store`. Requests starting after rotation or deletion see the revocation. A read that already obtained a committed snapshot may complete. Rotation preserves the representation and validators when the ICS bytes stay the same.

A successful GET returns `text/calendar; charset=utf-8`, `Content-Disposition: inline; filename="calendar.ics"`, `Cache-Control: private, no-cache`, and a strong ETag containing the quoted SHA-256 of the identity-encoded bytes. HEAD returns corresponding metadata with no body. Last-Modified represents the most recent byte change, with HTTP-date precision. [RFC 9110 §§8.8, 9.3.2](https://www.rfc-editor.org/rfc/rfc9110.html#section-8.8), [RFC 9111 §5.2.2](https://www.rfc-editor.org/rfc/rfc9111.html#section-5.2.2).

Apply If-Match with strong comparison. Use If-Unmodified-Since when If-Match is absent and the date validator is reliable. A failed If-Match or If-Unmodified-Since returns `412`. If-None-Match supports weak comparison, lists and `*`, and takes precedence over If-Modified-Since. Return `304` with Date, ETag, Cache-Control and Last-Modified when available, and no body. If changes share a second or the clock moves backward, rely on ETag until a byte change has a timestamp greater than the previous high-water mark. A returned Last-Modified cannot be later than Date. [RFC 9110 §§8.8.2, 13.1–13.2, 15.4.5](https://www.rfc-editor.org/rfc/rfc9110.html#section-13.2).

Apply per-IP limits, an additional invalid-token budget and a global concurrency limit. Trust forwarded IPs only from configured proxies. Enforce request and generated-feed limits. Log request IDs, route templates, status, latency and applicable resource IDs, with credentials, raw feed URLs and calendar bodies redacted in both the application and reverse proxy.

## Conformance and compatibility

The [format conformance research](format-conformance.md) documents the draft semantic validation rules, canonical equivalences and interoperability checks. Its [fixture manifest](../internal/calendar/testdata/calendar-conformance.json) pairs API requests with expected ICS or problem responses.

| Check | Pass criteria |
| --- | --- |
| API examples | Validate accepted and rejected JSON, error locations, calendar metadata, event replacement, patch groups, repeatable properties and unsupported extension handling. |
| ICS fixtures | Check exact bytes for CRLF, UTF-8 folding, escaping, all-day end dates, UTC, floating time, DST, recurrence exceptions, alarms and empty calendars. Parse the output independently and inspect the resulting semantics. |
| Client subscriptions | Record client version and polling behavior. Subscribe over HTTPS to an empty feed, add an event, update the same UID, delete the final event, and add a new event. Check all-day dates, DST and moved exceptions. Outlook documents that updates can take more than 24 hours. [Google Calendar Help](https://support.google.com/calendar/answer/37100?hl=en), [Apple Support](https://support.apple.com/en-us/102301), [Microsoft Support](https://support.microsoft.com/en-us/outlook/import-or-subscribe-to-a-calendar-in-outlook-com-or-outlook-on-the-web?ad=us&rs=en-us&ui=en-us). |
| Contract behavior | Exercise ownership isolation, stale preconditions, atomic snapshot rejection, token revocation, lost responses, delete versus sync, and GET/HEAD/304. |

Maintain backward compatibility after v1 release. Compatible response fields and endpoints may be added. Changes to a field's meaning, resource identity or preconditions require a new API version. Confirm the calendar profile, producer ownership of UID and VTIMEZONE, and the empty-calendar compatibility result before treating the format contract as final.

## Deferred implementation decisions

The service uses Go with `net/http`, SQLite WAL through a CGO driver, generated ICS stored as a BLOB, and YAML configuration. The feed defaults to port 8080 and management defaults to loopback port 8081. See the [setup instructions](../README.md) for TLS termination and configuration. The storage invariant is that the canonical data and the corresponding feed become visible together. Validation or generation failure leaves the previous committed state intact. Feed bytes and validators come from the same committed state.

Evaluate indexes for master and exception identity, transaction boundaries, revision checks, snapshot reconciliation, serialization placement, the SQLite driver, WAL durability and checkpointing after format conformance. Measure read and write latency, throughput, RAM, CPU, WAL growth and contention on ordinary and large calendars. The workload estimate of 10,000 calendars with 300 events each, 1 KiB structured data per event, 512 B of ICS and 30% overhead on the structured data is approximately 5.15 GiB before WAL and backups. Backup retention and restore procedures remain operational decisions. [Go net/http](https://pkg.go.dev/net/http), [SQLite WAL](https://sqlite.org/wal.html), [SQLite backup](https://sqlite.org/backup.html).
