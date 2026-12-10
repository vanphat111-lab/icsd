# icsd API and ICS Format Conformance

[Technical specification](technical-spec.md) · [OpenAPI](openapi.yaml) · [Conformance fixtures](../internal/calendar/testdata/calendar-conformance.json)

## Validation boundaries

Keep OpenAPI responsible for the JSON envelope and jCal tuple shape. Apply the v1 iCalendar profile as a second validation layer. A schema-valid request can still be invalid as calendar data. For example, the current `EventWrite` accepts a VEVENT with an empty property list, a DATE tuple containing a JSON number, and a SUMMARY tuple containing two values. All three should return `422 invalid_calendar_data` from the semantic validator. Tightening the OpenAPI tuple to reject these examples would change their observable status to `400`. [OpenAPI event schema](openapi.yaml), [RFC 7265 §§3.3–3.6](https://www.rfc-editor.org/rfc/rfc7265.html#section-3.3).

| Layer | Rules | Error |
| --- | --- | --- |
| JSON decoding | Valid UTF-8 and JSON, unique keys after JSON escape decoding, and valid Unicode scalar values. Reject unpaired escaped surrogates before mapping values to the canonical model. JSON Schema cannot recover duplicate keys a decoder already discarded. | `400 invalid_request` |
| OpenAPI | Request envelope fields, required keys, tuple arity and tag, supported type identifier and parameter container shape. | `400 invalid_request` |
| Component and property | Given the component and property names, resolve the allowed type, number of values per tuple, number of tuples, allowed parameters, and managed fields. Apply value and parameter grammar and decoded value ranges. | `422 invalid_calendar_data` |
| Profile | Syntactically valid calendar features outside v1. Examples include EMAIL alarm and a registered property omitted from the profile. Distinguish this from a supported feature supplied with an invalid value. | `422 unsupported_calendar_data` |
| Calendar state | Resolve timezone references and recurrence masters, detect duplicate identities in a request, and validate the final snapshot or batch. Calendar state stays at the previous committed version on failure. | `422 invalid_calendar_data` |
| Limits | Request exceeds body bytes, or calendar exceeds a configured input complexity or generated output limit. Values for these limits can be selected later. | `413 request_too_large` or `422 resource_limit`, respectively |

Point body errors at the submitted JSON using JSON Pointer. For a missing property without an actual tuple, point at its containing property list, such as `/component/1`. For duplicate tuples or identities, point at the later occurrence. Preserve the original input coordinates even if canonical storage reorders properties. [RFC 6901](https://www.rfc-editor.org/rfc/rfc6901.html), [RFC 9457](https://www.rfc-editor.org/rfc/rfc9457.html).

### Property definitions to lock down

The [technical specification](technical-spec.md#icalendar-v1-profile) lists the supported properties by component. These definitions clarify differences that need separate rules in a validator. Cardinality counts repeated property tuples. Value count counts the entries after the tuple's type identifier.

| Property | Tuple cardinality and values | Additional rule |
| --- | --- | --- |
| UID | One per VEVENT, one TEXT value | Keep the decoded string exactly. Use it with recurrence identity for matching. |
| DTSTART, DTEND, RECURRENCE-ID | One DTSTART per VEVENT and at most one each of DTEND and RECURRENCE-ID. Each has one DATE or DATE-TIME. | DATE never has TZID. UTC DATE-TIME uses the `Z` form without TZID. Zoned local DATE-TIME resolves to a supplied VTIMEZONE. Calendar PATCH cannot break existing references. |
| DURATION | At most one per VEVENT and one value | Excludes DTEND. DATE events use whole days or weeks. Preserve nominal day or week units across DST, so `P1D` and `PT24H` cannot be treated as interchangeable. |
| SUMMARY, CATEGORIES, RESOURCES | SUMMARY is at most one tuple with one TEXT value. CATEGORIES and RESOURCES may each repeat. Each of their tuples contains one or more TEXT values. | A comma inside a value is escaped in ICS. The separator between values stays a literal comma. |
| NAME, DESCRIPTION | A VCALENDAR may carry multiple language variants. VEVENT and the DISPLAY alarm follow their own cardinalities. | Match LANGUAGE tags case-insensitively for duplicate detection and allow at most one default variant at VCALENDAR level. |
| ATTENDEE, ORGANIZER | ATTENDEE may repeat. ORGANIZER is at most one. Each tuple contains one CAL-ADDRESS. | Validate scalar and list parameters independently of repeated tuples. A list-valued MEMBER or DELEGATED-TO uses an array. A single-valued CN may arrive as a string or one-element array. |
| RRULE | At most one per master. One RECUR object. | Validate FREQ and allowed rule-part combinations, COUNT/UNTIL exclusivity, integer ranges and UNTIL form for the event or observance. Preserve the rule on output. |
| EXDATE, RDATE | They can each repeat and have one or more values of the same type in a single tuple. | EXDATE accepts DATE or DATE-TIME. RDATE also accepts PERIOD for DATE-TIME masters in the v1 profile. Both keep the time mode and TZID rules from the profile. |
| GEO, PERIOD | GEO is one structured value containing two numbers. Each PERIOD is one structured value containing two strings. | Validate latitude/longitude coordinates and decimal lexical output. PERIOD has a start and either a strictly later end or a positive duration. |
| TRIGGER, ACTION, DISPLAY DESCRIPTION | Each is required once on a DISPLAY alarm, with one value per tuple. | Validate the absolute UTC or relative trigger and check that any requested end anchor exists. |
| X-* | Repeated where allowed by the component grammar. An `unknown` tuple carries exactly one opaque string. | Keep the opaque input as value text, reject raw line breaks and disallowed controls, and omit the ICS VALUE parameter for `unknown`. Explicitly typed extensions use the corresponding encoder. |

Reject a `value` entry inside the jCal parameter map. The tuple's third element carries that information. jCal permits string and one-element array spellings for single-valued parameters. A list-valued parameter uses an array even when there is only one member. [RFC 7265 §§3.4–3.6, 5](https://www.rfc-editor.org/rfc/rfc7265.html#section-3.4), [RFC 5545 §§3.2–3.3, 3.6–3.8](https://www.rfc-editor.org/rfc/rfc5545.html#section-3.2), [RFC 7986 §§5–6](https://www.rfc-editor.org/rfc/rfc7986.html#section-5).

## Canonical equality

For v1, use a bounded set of equivalences that can be documented and tested. The server accepts equivalent producer snapshots without incrementing the event's SEQUENCE or changing the feed ETag. The following table includes proposed choices that go beyond the RFC wire grammar.

| Input variation | Proposed v1 treatment |
| --- | --- |
| JSON whitespace, object-key order and ordering of different property names | Ignore. Canonical ICS orders parameter keys and property groups. |
| Scalar parameter as `"vi"` or `["vi"]` where LANGUAGE is allowed | Accept both and store the scalar. Reject arrays with multiple entries for scalar parameters. |
| RRULE key order and explicit `interval: 1` or `wkst: "MO"` | Ignore key order and omit these explicit default fields in the canonical rule. Accept both scalar and one-element array input for a BY-part and normalize to an array. Emit parts in this order when present: `FREQ`, `UNTIL`, `COUNT`, `INTERVAL`, `BYSECOND`, `BYMINUTE`, `BYHOUR`, `BYDAY`, `BYMONTHDAY`, `BYYEARDAY`, `BYWEEKNO`, `BYMONTH`, `BYSETPOS`, `WKST`. |
| Order within repeated property groups, multi-value lists, BY-part arrays or alarm lists | Preserve. Reordering can change canonical bytes in v1. |
| Order of events in a snapshot | Ignore. Serialize by UID and recurrence identity, with the master before exceptions. |
| Unicode code points in TEXT, UID, TZID, URI and opaque extensions | Preserve decoded content. Keep case and Unicode normalization intact in identity values and URI strings. Logical newlines in TEXT use LF before ICS escaping. |
| Same instant supplied in UTC or in a named timezone. Equivalent-looking representations such as `P1D` and `PT24H`. | Preserve time mode and duration units. Canonical equality only applies the transformations declared here. |

Normalizing a scalar parameter follows jCal's two allowed representations. RRULE defaults follow the iCalendar rule value. The decision to elide known defaults in output is an icsd convention. [RFC 7265 §§3.5.2, 3.6.10](https://www.rfc-editor.org/rfc/rfc7265.html#section-3.5.2), [RFC 5545 §§3.3.6, 3.3.10](https://www.rfc-editor.org/rfc/rfc5545.html#section-3.3.10).

Preserve the case of jCal RECUR tokens on input. Interpret known tokens case-insensitively where RFC 5545 permits it, and use uppercase known tokens in the canonical ICS. The defaults in the table apply to the meaning of those known tokens.

## Timezone and recurrence cases

| Case | Standard behavior and v1 decision |
| --- | --- |
| VTIMEZONE exists but its observances have limited coverage | RFC 5545 requires valid timezone information for all recurrence instances that use the definition. Require the producer definition to cover the event set, including any occurrences before its first observance. For unbounded zoned recurrence, use an ongoing observance rule or a definition with a final persistent offset. A final transition can define the continuing offset, so lack of a future transition alone does not establish a coverage error. Keep exact coverage checks and resource bounds for the validator design. [RFC 5545 §3.6.5](https://www.rfc-editor.org/rfc/rfc5545.html#section-3.6.5). |
| Explicit local time in the DST gap or repeated hour | Resolve a gap using the offset immediately before the transition and a repeated time using the first occurrence. Keep the original local value and TZID on the wire. In the New York fixture, 02:30 during the March gap resolves to 07:30Z. 01:30 during the November repeated hour resolves to 05:30Z. [RFC 5545 §3.3.5](https://www.rfc-editor.org/rfc/rfc5545.html#section-3.3.5). |
| RRULE generates a nonexistent local time or invalid date | Skip the generated instance without consuming COUNT. Keep RRULE symbolic in the feed. [RFC 5545 §3.3.10](https://www.rfc-editor.org/rfc/rfc5545.html#section-3.3.10). |
| UNTIL across event time modes | Use DATE for an all-day DTSTART, a local DATE-TIME for a floating DTSTART, and UTC DATE-TIME for UTC and zoned DTSTART. STANDARD and DAYLIGHT observances always use UTC UNTIL, even though their own DTSTART is local. Under the v1 leap-second restriction, decide explicitly whether to reject BYSECOND=60 as well. [RFC 5545 §3.3.10](https://www.rfc-editor.org/rfc/rfc5545.html#section-3.3.10). |
| EXDATE removes the first DTSTART | Exclude it from the visible recurrence set and retain the original DTSTART on the master, including for identity and expansion. [RFC 5545 §3.8.5.1](https://www.rfc-editor.org/rfc/rfc5545.html#section-3.8.5.1). |
| Exception moves the original occurrence | Keep UID and the original RECURRENCE-ID. Emit the new time as the exception's DTSTART. v1 rejects the same recurrence identity in both EXDATE and an exception to keep cancellation and movement unambiguous. [RFC 5545 §3.8.4.4](https://www.rfc-editor.org/rfc/rfc5545.html#section-3.8.4.4). |
| RRULE and RDATE PERIOD share a start | One instance uses the duration in the PERIOD. Recommend rejecting conflicting PERIOD durations for the same start as a v1 profile rule, with a separate fixture before adopting that rule. [RFC 5545 §§3.8.5.3, 8.1](https://www.rfc-editor.org/rfc/rfc5545.html#section-3.8.5.3). |

For the March recurrence fixture, the weekly COUNT of four yields March 1, 15, 22 and 29 before exclusions. The March 8 gap does not consume COUNT. EXDATE removes March 1 and 22. The March 15 override appears at 04:00 local. The March 29 PERIOD gives that instance a two-hour duration. The fixture tests this outcome as a contract expectation alongside the exact ICS bytes.

An offline check with Python `dateutil.rrule` 4.0.0 and a zone-aware DTSTART included March 8 at 02:30 in the raw results and consumed one of the four COUNT slots. The local-time existence check marked that instance nonexistent. Dropping it after expansion would still omit March 29 from the RRULE result. The dedicated `rrule-count-skips-dst-gap` fixture expects March 29 without an RDATE, so it exposes this discrepancy directly. [RFC 5545 §3.3.10](https://www.rfc-editor.org/rfc/rfc5545.html#section-3.3.10).

## Fixture verification and subscriptions

The [fixture manifest](../internal/calendar/testdata/calendar-conformance.json) records the API operation, prerequisites, JSON request and expected outcome. For successful cases, join `icsLines` with CRLF and append a final CRLF to obtain the expected bytes. The collection covers an exclusive all-day end, escaping and folding with Vietnamese text, floating time, empty ICS, zoned recurrence, a producer-defined timezone, and explicit DST gap/overlap. Rejected cases record expected status, code and JSON Pointer.

The accepted ICS examples were read with the independent Python `icalendar` 7.3.3 parser. Checks covered physical line lengths, decoded TEXT and parameter values, date and time types, DST offsets, the original RECURRENCE-ID, PERIOD duration and a non-IANA TZID supplied by the producer. OpenAPI validation verifies request shape separately. These checks provide an offline baseline for a future service conformance test.

| Subscription check | Observable result |
| --- | --- |
| Subscribe to initially empty HTTPS feed | Client creates a subscription with zero events. The endpoint serves the VTIMEZONE-only fixture with HTTP 200. |
| First event and same-UID update | After the client fetches the updated representation, it shows one event, then updates that event in place across another poll. |
| Delete the last event and add a new event | The final old event disappears. The subscription URL stays active. A later event arrives without resubscribing. |
| Zoned and floating test events | The client preserves all-day boundaries, displays the local time rules correctly and applies the moved recurrence to the right instance. Check a second viewer timezone for floating times. |
| Conditional polling and rotation | Observe the actual request headers and responses. Keep publication time, first fetch time and first UI change separately. An old URL used after revocation receives 404 even with a cached validator. |

Use a separate subscription in Google Calendar on the web, Apple Calendar on macOS and Outlook on the web. Record product and version, account timezone and refresh intervals. Use a dedicated HTTPS test feed with synthetic events and compare feed state at each fetch to what the UI displays. Google documents subscription by URL, Apple offers subscription refresh controls on macOS, and Microsoft says Outlook updates can take over 24 hours. The vendor documentation does not establish the VTIMEZONE-only or final-event-deletion behavior. Client results remain pending until this matrix can be executed on a hosted feed. [Google Calendar Help](https://support.google.com/calendar/answer/37100?hl=en), [Apple Calendar User Guide](https://support.apple.com/guide/calendar/subscribe-to-calendars-icl1022/mac), [Microsoft Support](https://support.microsoft.com/en-us/outlook/import-or-subscribe-to-a-calendar-in-outlook-com-or-outlook-on-the-web).

## Remaining decisions

Adopt the semantic validation and canonical equality rules as v1 after reviewing their examples. Decide whether to accept conflicting RDATE PERIOD values or reject them, how to handle BYSECOND=60, and what evidence establishes timezone coverage for unbounded events. Treat subscription results as the release gate for the empty calendar fixture. Evaluate recurrence algorithms, reconciler design and database mechanics after these input and output rules are stable.
