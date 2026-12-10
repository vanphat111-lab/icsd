# Đặc tả kỹ thuật icsd v1

[English](technical-spec.md) · [OpenAPI 3.1](openapi.yaml) · [Nghiên cứu chuẩn hóa định dạng](format-conformance.md)

icsd là dịch vụ tự host để producer quản lý lịch qua HTTP và phát iCalendar subscription feed. UTHCalendar là tích hợp đầu tiên. Mọi producer dùng cùng hợp đồng. Ưu tiên hiện tại là xác định API nhận dữ liệu nào và ICS đầu ra phải biểu diễn dữ liệu đó ra sao.

## Thứ tự nghiên cứu

| Thứ tự | Trọng tâm | Tiêu chí hoàn thành |
| --- | --- | --- |
| 1 | Đầu vào API và mô hình canonical | Chốt schema JSON, các giá trị và tham số iCalendar được nhận, và lỗi validation. Có ví dụ hợp lệ và không hợp lệ, gồm cách phân biệt lỗi `400` và `422`. |
| 2 | Đầu ra ICS | Ghép đầu vào hợp lệ với bytes ICS mong đợi. Đối chiếu UTF-8, CRLF, folding, escaping, timezone, recurrence và feed rỗng với profile RFC và parser độc lập. Kiểm thử riêng hành vi đăng ký trên các client được hỗ trợ. |
| Sau | Thuật toán triển khai | Đánh giá cách kiểm tra recurrence, reconcile snapshot, sinh feed, ranh giới transaction, locking và index sau khi chốt hợp đồng đầu vào và đầu ra. Dùng benchmark để chọn driver, pool và các giới hạn hiệu năng. |

Hành vi HTTP, định danh và tính nguyên tử là yêu cầu hợp đồng khi ảnh hưởng đến producer hoặc subscriber. Schema lưu trữ và thuật toán thuộc giai đoạn triển khai.

Service hiện dùng Go `net/http` và SQLite WAL. Feed mặc định cổng 8080, Management API mặc định cổng 8081 trên loopback. [Hướng dẫn chạy](../README.md).

## Phạm vi và kiến trúc

| Trạng thái | Nội dung |
| --- | --- |
| Yêu cầu dự án | Hai HTTP listener trong cùng process. Management API dùng Bearer API key và cô lập theo producer. Feed HTTPS dùng URL có capability token. Hỗ trợ calendar lifecycle, event CRUD, batch, snapshot, conditional GET/HEAD, persistence, rate limit và structured logging. |
| Ranh giới trách nhiệm | Producer quản lý người dùng, dữ liệu nguồn, lịch chạy đồng bộ và vòng đời calendar. icsd lưu và phát dữ liệu đã commit. Feed đọc dữ liệu nội bộ. |
| Ngoài phạm vi | Tài khoản người dùng, UI, Admin API, CLI quản trị, OAuth2, JWT, RBAC, CalDAV, Redis, message broker, microservices, tự đồng bộ nguồn ngoài và tự xóa lịch không hoạt động. |
| Phương án triển khai | Go với `net/http`, SQLite WAL, relational + JSON, BLOB ICS sinh khi ghi, YAML và Docker. Feed mặc định cổng 8080, management cổng 8081. Driver, kích thước pool và ngưỡng giới hạn cần đo. [Go net/http](https://pkg.go.dev/net/http), [SQLite WAL](https://sqlite.org/wal.html). |

## Mô hình canonical

Dùng tuple theo RFC 7265 cho component và property. Bao ngoài là JSON của API, với metadata nghiệp vụ và identity do icsd quản lý. So với JSON mỗi property một field, tuple giữ được tên lặp, tham số, giá trị kiểu cụ thể và component con mà vẫn dùng được quy tắc chuyển đổi jCal. icsd chọn một profile jCal có validation theo component. Envelope API dùng `application/json`. [RFC 7265 §§3–5](https://www.rfc-editor.org/rfc/rfc7265.html#section-3).

| Phần | Dữ liệu |
| --- | --- |
| Calendar | `id`, `producer_id`, `external_id`, hash token, `revision`, timestamps. `external_id` bất biến trong vòng đời calendar và duy nhất theo producer. |
| Calendar metadata | `properties` là danh sách tuple cấp VCALENDAR. `timezones` là danh sách component VTIMEZONE. Hai danh sách mặc định rỗng. |
| Event | `id`, `calendar_id`, `uid`, recurrence key, `sequence`, timestamps và tuple VEVENT. Thành phần versioning do server thêm khi render response và ICS. |
| Feed | Bản suy ra từ metadata và toàn bộ VEVENT của một calendar. Lưu bytes UTF-8, strong ETag và thời điểm bytes thay đổi. |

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

Component có dạng `[name, properties, children]`. Property có dạng `[name, parameters, valueType, ...values]`. Tên ở dạng lowercase ASCII. Parameter là map từ tên tới chuỗi hoặc danh sách chuỗi theo định nghĩa của parameter. `VALUE` được suy ra từ `valueType`, với ngoại lệ bắt buộc theo ABNF như `REFRESH-INTERVAL;VALUE=DURATION`, và property không có kiểu mặc định như SOURCE hay CONFERENCE. `GEO` và `PERIOD` dùng giá trị cấu trúc theo jCal. `RECUR` dùng object với phần tử rule kiểu cụ thể. Các kiểu v1 gồm `text`, `uri`, `cal-address`, `integer`, `float`, `date`, `date-time`, `duration`, `period`, `recur`, `utc-offset`, và `unknown` trong phạm vi extension bên dưới. [RFC 7265 §§3.4–3.6, 5](https://www.rfc-editor.org/rfc/rfc7265.html#section-3.4), [RFC 7986 §5.7](https://www.rfc-editor.org/rfc/rfc7986.html#section-5.7).

Server từ chối JSON có key trùng, UTF-8 lỗi, số không đúng kiểu hoặc vượt miền của property. So sánh canonical dùng tên lowercase, map key theo thứ tự cố định, property group theo tên và các giá trị đã parse đúng kiểu. Giữ thứ tự trong cùng group, danh sách multi-value và danh sách alarm. Sắp VTIMEZONE theo TZID và VEVENT theo UID rồi recurrence key, master trước exception. Dùng quy tắc này cho no-op và serialize để tránh thay đổi representation chỉ vì producer đổi thứ tự các event trong snapshot.

### Profile iCalendar v1

Bảng dùng `1` cho đúng một, `0..1` cho tùy chọn đơn và `0..n` cho phép lặp property. Mỗi dòng chỉ cho phép value type và parameter hợp lệ trong ABNF của property. Tham số mở rộng `x-*` chỉ được nhận tại vị trí cho phép `other-param`. Tham số cấu trúc thường dùng gồm `language` và `altrep` trên TEXT được RFC cho phép, `tzid` trên local DATE-TIME được tham chiếu, `reltype` trên RELATED-TO, và các parameter RFC 5545 dành riêng cho ORGANIZER, ATTENDEE và TRIGGER. [RFC 5545 §§3.2, 3.6–3.8](https://www.rfc-editor.org/rfc/rfc5545.html#section-3.2), [RFC 7986 §§5–6](https://www.rfc-editor.org/rfc/rfc7986.html#section-5).

| Component | Property và cardinality | Kiểu hoặc điều kiện |
| --- | --- | --- |
| VCALENDAR | VERSION, PRODID, CALSCALE (1 mỗi loại) | Server đặt `2.0`, `-//icsd//EN`, `GREGORIAN`. |
| VCALENDAR | NAME, DESCRIPTION (0..n); COLOR, SOURCE, REFRESH-INTERVAL, URL (0..1 mỗi loại) | TEXT, URI hoặc DURATION theo RFC. COLOR dùng tên màu CSS3. Các giá trị NAME hoặc DESCRIPTION lặp phải có LANGUAGE phân biệt theo từng nhóm, tối đa một giá trị mặc định thiếu LANGUAGE. REFRESH-INTERVAL dương. SOURCE là URI công khai tùy chọn do producer khai báo. Server không tự chèn URL capability vào ICS. |
| VEVENT | UID, DTSTART, DTSTAMP (1 mỗi loại) | UID TEXT, DTSTART DATE hoặc DATE-TIME. DTSTAMP do server đặt với UTC. |
| VEVENT | DTEND hoặc DURATION (tối đa một trong hai), RECURRENCE-ID, RRULE (0..1 mỗi loại) | DTEND và RECURRENCE-ID là DATE hoặc DATE-TIME. DURATION dương. RRULE là RECUR. |
| VEVENT | SUMMARY, DESCRIPTION, LOCATION, CLASS, STATUS, TRANSP, COLOR (0..1 mỗi loại) | TEXT. STATUS nhận TENTATIVE, CONFIRMED hoặc CANCELLED. TRANSP nhận OPAQUE hoặc TRANSPARENT. CLASS nhận PUBLIC, PRIVATE, CONFIDENTIAL hoặc token mở rộng hợp lệ. COLOR dùng tên màu CSS3. |
| VEVENT | CREATED, LAST-MODIFIED, SEQUENCE (1 mỗi loại trong output) | Server quản lý, timestamps UTC và SEQUENCE là integer từ 0 đến 2147483647. |
| VEVENT | ORGANIZER, URL, GEO, PRIORITY (0..1 mỗi loại) | CAL-ADDRESS, URI, cặp FLOAT và INTEGER 0–9 tương ứng. |
| VEVENT | ATTENDEE, CONTACT, CATEGORIES, COMMENT, RESOURCES, RELATED-TO, ATTACH, CONFERENCE, RDATE, EXDATE (0..n mỗi loại) | ATTENDEE là CAL-ADDRESS. CONTACT, COMMENT và RELATED-TO là TEXT. CATEGORIES và RESOURCES là danh sách TEXT. ATTACH và CONFERENCE chỉ nhận URI. RDATE nhận DATE, DATE-TIME hoặc PERIOD. EXDATE nhận DATE hoặc DATE-TIME. |
| VTIMEZONE | TZID (1), LAST-MODIFIED và TZURL (0..1 mỗi loại), STANDARD/DAYLIGHT (ít nhất một component con) | TZID TEXT phân biệt hoa thường, LAST-MODIFIED UTC, TZURL URI. |
| STANDARD/DAYLIGHT | DTSTART, TZOFFSETFROM, TZOFFSETTO (1 mỗi loại); RRULE (0..1); RDATE, TZNAME, COMMENT (0..n mỗi loại) | DTSTART và RDATE là local DATE-TIME không có TZID, offset là UTC-OFFSET. RRULE là RECUR. TZNAME và COMMENT là TEXT. |
| VALARM | ACTION, TRIGGER, DESCRIPTION (1 mỗi loại); DURATION và REPEAT (0..1 mỗi loại, đi cùng nhau) | v1 hỗ trợ DISPLAY. TRIGGER là UTC DATE-TIME hoặc relative DURATION, với `RELATED=START/END` khi phù hợp. DURATION dương, REPEAT dương. Trigger tương đối cần mốc bắt đầu hoặc kết thúc hợp lệ theo RFC. |
| VCALENDAR, VEVENT, VTIMEZONE, STANDARD/DAYLIGHT, VALARM | X-* (0..n nơi ABNF cho phép) | Giữ tên, tham số, số lần lặp, kiểu và giá trị. |

VCALENDAR có VEVENT và VTIMEZONE trực tiếp. VEVENT có thể chứa nhiều VALARM. VALARM và các observance STANDARD/DAYLIGHT không có component con. Tên component, property và parameter thuộc IANA nhưng ngoài profile trả `422 unsupported_calendar_data` nếu request qua được schema OpenAPI. Với property `x-*` chưa biết kiểu mặc định, nhận một chuỗi kiểu `unknown` giữ nguyên value text theo jCal, hoặc kiểu v1 tường minh sinh `VALUE`. Opaque value cấm dữ liệu điều khiển và chỉ được render sau dấu phân cách value. METHOD, REQUEST-STATUS, AUDIO/EMAIL alarm, ATTACH dạng BINARY, RANGE=THISANDFUTURE, VTODO, VJOURNAL và VFREEBUSY nằm ngoài v1. RFC 7529, 9073 và 9074 là ứng viên mở rộng, gồm RSCALE, các thành phần published event mới và VALARM extensions. [RFC 7265 §5](https://www.rfc-editor.org/rfc/rfc7265.html#section-5), [IANA iCalendar](https://www.iana.org/assignments/icalendar), [RFC 7529](https://www.rfc-editor.org/rfc/rfc7529.html), [RFC 9073](https://www.rfc-editor.org/rfc/rfc9073.html), [RFC 9074](https://www.rfc-editor.org/rfc/rfc9074.html).

| Property | Parameter chuẩn nhận ở v1 |
| --- | --- |
| NAME, SUMMARY, DESCRIPTION, LOCATION, COMMENT, CONTACT, RESOURCES | `ALTREP` là URI và `LANGUAGE` là language tag. |
| CATEGORIES, TZNAME | `LANGUAGE` là language tag. |
| DTSTART, DTEND, RECURRENCE-ID, RDATE, EXDATE | `TZID` là một chuỗi, chỉ trên dạng giờ local gắn zone. VTIMEZONE observance dùng local time và không có `TZID`. `VALUE` xuất theo kiểu. |
| ORGANIZER | `CN`, `DIR`, `SENT-BY`, `LANGUAGE`. DIR là URI, SENT-BY là CAL-ADDRESS, LANGUAGE áp dụng cho CN. |
| ATTENDEE | Cùng các parameter của ORGANIZER, thêm `CUTYPE`, `MEMBER`, `ROLE`, `PARTSTAT`, `RSVP`, `DELEGATED-TO`, `DELEGATED-FROM`. MEMBER và hai parameter DELEGATED là danh sách CAL-ADDRESS. PARTSTAT dùng tập giá trị cho VEVENT. |
| ATTACH | `FMTTYPE` là media type. Profile URI không dùng `ENCODING`. |
| RELATED-TO | `RELTYPE` theo RFC 5545, mặc định PARENT. |
| CONFERENCE | `FEATURE` là danh sách feature token và `LABEL` là chuỗi. |
| TRIGGER | `RELATED` chỉ áp dụng trên DURATION, mặc định START. END yêu cầu DTEND hoặc DTSTART và DURATION. Dạng DATE-TIME tuyệt đối bắt buộc dùng UTC. |

Các parameter trên là tùy chọn đơn, kể cả khi giá trị của một parameter là danh sách. Dùng grammar của property cho `VALUE` bắt buộc và extension parameter. Khi phát feed, ORGANIZER, ATTENDEE và VALARM chỉ là dữ liệu lịch để client diễn giải. [RFC 5545 §§3.2, 3.8](https://www.rfc-editor.org/rfc/rfc5545.html#section-3.2), [RFC 7986 §§5.11, 6.2–6.3](https://www.rfc-editor.org/rfc/rfc7986.html#section-5.11).

### Thời gian, UID và recurrence

- DATE là ngày lịch và DTEND là mốc loại trừ. DTEND, nếu có, phải sau DTSTART và dùng cùng loại giá trị. v1 yêu cầu cùng chế độ thời gian và cùng TZID khi local có múi giờ. Với DATE, DURATION dùng tuần hoặc ngày. Khi thiếu cả DTEND và DURATION, DATE kéo dài một ngày, DATE-TIME kết thúc tại DTSTART. [RFC 5545 §3.6.1](https://www.rfc-editor.org/rfc/rfc5545.html#section-3.6.1).
- DATE-TIME theo jCal có ba dạng. UTC có hậu tố `Z`. Local có `TZID` tra đúng một VTIMEZONE trong calendar. Floating có giờ địa phương và không có TZID. v1 từ chối số giây nhuận `60`, fractional seconds và numeric offset trong DATE-TIME. Producer cung cấp cả VTIMEZONE cho các chuỗi lặp dùng local time. Với local time được khai báo tường minh, giờ lặp trong DST dùng lần đầu và giờ không tồn tại dùng offset trước điểm chuyển. Khi RRULE sinh một giờ local không tồn tại, bỏ occurrence đó theo RFC. [RFC 5545 §§3.3.5, 3.3.10, 3.6.5](https://www.rfc-editor.org/rfc/rfc5545.html#section-3.3.5).
- Calendar PATCH thay thế danh sách timezone. Thêm zone hoặc bỏ zone chưa có tham chiếu là hợp lệ. Thay định nghĩa hoặc bỏ TZID đang được event tham chiếu trả `422`. Muốn đổi định nghĩa, thêm TZID mới rồi đổi các event tham chiếu trong một batch hoặc snapshot. Timezone do producer cung cấp là nguồn quy tắc của feed. icsd không cần lấy TZURL qua mạng.
- Producer cấp UID ổn định và có tính duy nhất toàn cục, ưu tiên UUID ngẫu nhiên cho mỗi sự kiện nguồn. Master và mọi exception dùng chung UID. Revision, feed token và database ID độc lập với UID. Server đảm bảo uniqueness trong calendar. Producer giữ UID qua các lần cập nhật của cùng sự kiện và dùng UID mới cho sự kiện khác. [RFC 5545 §§3.8.4.4, 3.8.4.7](https://www.rfc-editor.org/rfc/rfc5545.html#section-3.8.4.4), [RFC 7986 §5.3](https://www.rfc-editor.org/rfc/rfc7986.html#section-5.3).
- Master có key `(uid, NULL)`. Exception dùng `(uid, recurrence_key)`, với recurrence key là tuple chuẩn hóa gồm value type, chế độ UTC/local/floating (hoặc DATE), TZID khi có và giá trị RECURRENCE-ID gốc. Exception dùng đúng dạng thời gian của DTSTART trên master. Exception bị dời vẫn giữ RECURRENCE-ID gốc. Nếu cần đổi UID hoặc recurrence key, thay tập qua snapshot hoặc xóa rồi tạo. Delete master qua CRUD xóa cùng các exception. Snapshot bỏ master và giữ exception trả `422`.
- v1 hỗ trợ RRULE Gregorian của RFC 5545, tối đa một RRULE cho mỗi master. Từ chối giá trị lặp trong cùng BY-part, `BYSECOND=60` và các PERIOD cùng mốc bắt đầu có giá trị xung đột. Áp dụng các ràng buộc như COUNT và UNTIL loại trừ nhau, UNTIL đúng loại và quy tắc UTC, cùng DTSTART khớp pattern. RDATE và EXDATE khớp chế độ thời gian và TZID của master, với RDATE PERIOD chỉ áp dụng cho master DATE-TIME. Exception phải trỏ tới occurrence trong DTSTART ∪ RRULE ∪ RDATE trước khi trừ EXDATE, và v1 từ chối kết hợp EXDATE và exception cùng key để tránh kết quả mơ hồ. Exception không chứa RRULE, RDATE hoặc EXDATE. Chỉ kiểm tra membership cho key được khai báo với giới hạn công việc, thời gian và bộ nhớ. Vượt giới hạn trả `422 resource_limit`. Feed giữ rule và exception ở dạng ký hiệu, kể cả rule không có UNTIL. [RFC 5545 §§3.3.10, 3.8.4.4, 3.8.5](https://www.rfc-editor.org/rfc/rfc5545.html#section-3.3.10).
- Event mới có `SEQUENCE=0`. Khi canonical content của một VEVENT thay đổi, tăng SEQUENCE riêng của component đó, giữ CREATED và cập nhật LAST-MODIFIED cùng DTSTAMP theo thời điểm thay đổi. Thay đổi tuple của master vẫn giữ version của từng exception có tuple không đổi. No-op giữ version. Thao tác cần tăng SEQUENCE đã đạt giới hạn trả `422 sequence_exhausted`. `DTSTAMP` có nghĩa last revision time trong feed v1 vì VCALENDAR không có METHOD. Khi xóa, version metadata biến mất cùng event. Nếu producer cố ý tái xuất bản UID đã xóa, lịch sử version phía client có thể ảnh hưởng kết quả hiển thị. [RFC 5545 §3.8.7](https://www.rfc-editor.org/rfc/rfc5545.html#section-3.8.7).

### Validation và output

Kiểm tra cấu trúc, tên ASCII, cardinality, type và parameter trước khi render. Từ chối property do server quản lý trong input VEVENT. Khi nhận lại dữ liệu từ GET để replace, producer bỏ DTSTAMP, CREATED, LAST-MODIFIED và SEQUENCE khỏi tuple. Value TEXT mã hóa backslash, dấu phẩy, dấu chấm phẩy và newline theo RFC. Parameter mã hóa caret, quote và newline theo RFC 6868 rồi quote theo grammar iCalendar. Value không phải TEXT đi qua encoder theo type và từ chối CR/LF thô cùng control character trái grammar. Tên cấu trúc và marker BEGIN/END chỉ sinh từ tuple đã validate. Các URI được serialize theo type, không được server dereference. [RFC 5545 §§3.1–3.3](https://www.rfc-editor.org/rfc/rfc5545.html#section-3.1), [RFC 6868 §3](https://www.rfc-editor.org/rfc/rfc6868.html#section-3).

Serializer dùng UTF-8, CRLF và fold ở tối đa 75 octet, tính cả ký tự whitespace của continuation, giữ nguyên UTF-8 code point. Output ổn định theo canonical data, metadata do server quản lý và phiên bản serializer. Nếu bản nâng cấp serializer thay đổi bytes, regenerate và publish có kiểm soát để ETag phản ánh output mới. Không đưa producer ID, external ID, credential hoặc token vào ICS.

| Đầu vào | Kết quả |
| --- | --- |
| JSON lỗi, UTF-8 lỗi, key trùng, field ngoài envelope hoặc tuple sai cấu trúc | `400 invalid_request`. |
| Tuple đúng cấu trúc nhưng sai kiểu giá trị, parameter, cardinality, khoảng thời gian hoặc quan hệ recurrence | `422 invalid_calendar_data`. |
| Dữ liệu qua schema OpenAPI nhưng dùng property, component hoặc parameter ngoài profile | `422 unsupported_calendar_data`. |
| Request vượt giới hạn byte | `413 request_too_large`. |
| Calendar hợp lệ nhưng vượt giới hạn cấu trúc, recurrence hoặc feed | `422 resource_limit`. |

Kiểm tra schema OpenAPI trước. Ví dụ, tag `vtodo` tại vị trí schema yêu cầu `vevent` trả `400`. Một `valarm` qua schema nhưng có ACTION EMAIL trả `422 unsupported_calendar_data`.

### Ví dụ đầu vào API và đầu ra ICS tương ứng

Tuple VEVENT cả ngày ở trên sinh ICS dưới đây khi được tạo lúc `2026-12-09T08:00:00Z` trong calendar không có metadata. Ghi VERSION, PRODID và CALSCALE theo thứ tự trong ví dụ. Khi truyền qua HTTP, mỗi dòng kết thúc bằng CRLF, kể cả dòng cuối.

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

### Feed không có sự kiện

RFC 5545 §3.4 yêu cầu VCALENDAR chứa component. Đề xuất khi không có VEVENT và calendar chưa có VTIMEZONE, thêm VTIMEZONE cố định dưới đây. Calendar vẫn trả `200` trên URL hiện tại. Nếu calendar đã có VTIMEZONE do producer khai báo thì dùng các component đó. Dành riêng TZID `icsd-empty` cho serializer. Một VCALENDAR chỉ có header vi phạm yêu cầu component. VEVENT giả làm xuất hiện thêm dữ liệu lịch và VTODO đi ngoài profile. Khả năng client đăng ký lịch rỗng và bỏ sự kiện cuối cần xác minh trước khi phát hành. [RFC 5545 §§3.4, 3.6.5](https://www.rfc-editor.org/rfc/rfc5545.html#section-3.4).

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

## Management API

Toàn bộ operation, schema, header và status nằm trong [OpenAPI](openapi.yaml). Management dùng prefix `/api/v1`, request có body dùng `application/json` và mọi response đặt `Cache-Control: no-store`. Object field ngoài schema và JSON lỗi trả `400`. Tuple đúng cấu trúc nhưng vi phạm profile trả `422`. Mutation áp dụng theo state cuối trong một transaction. Create calendar trả `201` và `Location`. Delete và clear trả `204`. Việc xóa toàn bộ event giữ calendar, metadata và token. Delete calendar xóa calendar, events, token hash và feed trong một transaction. Cùng `external_id` có thể tạo lại với calendar ID và token ngẫu nhiên mới.

| Operation | Quy tắc |
| --- | --- |
| List calendar | Keyset theo ID, `limit` mặc định 50, tối đa 200. `external_id` là filter exact lấy tối đa một item và không dùng với cursor. Cursor opaque bind theo producer, query và limit. Thay đổi giữa các trang có thể làm thêm hoặc bỏ calendar so với trang trước. |
| List event | Keyset theo ID trong một calendar. Cursor bind theo producer, calendar và revision ở trang đầu. Nếu revision đổi, trả `409 stale_cursor` và bắt đầu lại từ trang đầu. Header `Calendar-Revision` phản ánh revision dùng để đọc trang. |
| Calendar PATCH | Chỉ sửa `metadata.properties` và `metadata.timezones`. Trường có mặt thay nguyên danh sách, `[]` xóa danh sách. Trường vắng giữ giá trị hiện tại. |
| Event POST/PUT | POST tạo mới theo identity, trùng trả `409`. PUT thay toàn bộ VEVENT của ID được chỉ định, giữ identity, sửa identity trả `422`. |
| Event PATCH | `properties` ánh xạ tên sang danh sách tuple thay toàn bộ nhóm đó. `[]` xóa nhóm. `alarms` có mặt thay toàn bộ VALARM. UID, RECURRENCE-ID và field server quản lý không sửa qua PATCH. |
| Batch upsert | Chỉ sử dụng identity iCalendar để match. Mỗi input thay toàn bộ producer-owned tuple của event đã có hoặc tạo event mới. Identity trùng trong cùng payload trả `422`. Giữ các event không có trong payload. Kết quả trả theo thứ tự input sau khi commit. |
| Snapshot PUT | Input `events` là tập đầy đủ, `[]` xóa hết. Match cùng identity giữ event ID và version nếu tuple giữ nguyên, thêm identity mới và xóa identity vắng. Validate toàn bộ graph sau khi reconcile. Trả revision và event count. |
| Clear và delete | Clear trên calendar rỗng là no-op. Delete event master xóa cả exception. Hard delete calendar giữ định danh đó vĩnh viễn ngoài vòng đời của các calendar mới. Sync tới calendar ID đã xóa trả `404`. |

### Revision, precondition và retry

Revision là số nguyên dương tối đa `9007199254740991`, bắt đầu từ 1 và tăng một lần mỗi mutation làm đổi trạng thái, kể cả rotate. No-op giữ revision. Nếu revision đã đạt giới hạn, chỉ thao tác cần tăng revision trả `409 revision_exhausted`. Mọi mutation của calendar đã tồn tại yêu cầu `If-Calendar-Revision: <revision>` và kiểm tra exact match tại commit. Header riêng áp dụng cho cùng trạng thái calendar qua nhiều URI, trong khi HTTP `If-Match` dùng validator của representation tại URI được yêu cầu. Management trả `Calendar-Revision` trên thành công có calendar cụ thể, trừ hard delete. Ownership và sự tồn tại của resource được kiểm tra trước khi trả `428` thiếu precondition hoặc `412` revision lệch. Một giá trị sai cú pháp hoặc nhiều dòng header trả `400`. Concurrent writer cùng revision chỉ có thể commit một thay đổi. [RFC 9110 §13.1.1](https://www.rfc-editor.org/rfc/rfc9110.html#section-13.1.1), [RFC 6585 §3](https://www.rfc-editor.org/rfc/rfc6585.html#section-3).

Snapshot worker lấy calendar ID và revision **trước khi** đọc dữ liệu nguồn. Trên `412`, bỏ payload đã chuẩn bị. Producer chỉ bắt đầu lại với dữ liệu nguồn mới nhất và revision mới đọc. Nếu nguồn có các bản đã đánh số hoặc cho phép đọc dữ liệu cache cũ, producer sắp thứ tự theo version của nguồn và bỏ dữ liệu lạc hậu trước khi gửi. Revision của icsd chỉ chứng minh base state chưa thay đổi. Điểm kiểm tra trong cùng commit ngăn write stale sau khi xóa, tái tạo hoặc publish snapshot mới. Hai job cùng base revision có thể hoàn thành ngược thứ tự thu thập. Job bị từ chối cần đọc lại nguồn nếu công việc vẫn còn hiệu lực.

| Trường hợp mất response | Phục hồi |
| --- | --- |
| Create | Retry cùng `external_id` trong khi producer vẫn muốn lịch tồn tại. Nếu `409`, tìm bằng `external_id` trong phạm vi producer, xác nhận vòng đời hiện tại rồi rotate có precondition nếu chưa có feed URL đã lưu. Producer phải serialize create/recovery với quyết định tắt hoặc đăng ký lại cùng external ID. |
| Rotate | Retry điều kiện cũ. Nếu lần trước chưa commit thì một lần rotate sẽ trả token mới. Nếu `412`, đọc calendar và chỉ rotate với revision mới khi đã phối hợp cùng các worker khác để lấy một URL hoạt động. Lưu URL nhận được trước khi phân phối. |
| Event POST, batch, snapshot, PATCH, PUT | Retry payload cùng precondition. `412` hoặc `409` cần đọc lại và đối chiếu nội dung/identity. Chỉ tạo lần ghi mới từ dữ liệu còn hiệu lực. Với snapshot, áp dụng quy tắc đọc lại nguồn. |
| Hard delete hoặc event delete | Sau mất response, `404` trên đúng ID cũ cho biết resource hiện đã vắng. Một calendar mới cùng external ID vẫn dùng ID khác. |

Phương án phục hồi bằng rotate giữ đúng yêu cầu token ngẫu nhiên và lưu hash. Retry create hoặc rotate đã commit có thể cần thêm một lần rotate, làm URL chưa nhận bị thu hồi. Idempotency key chỉ lưu kết quả đã commit có thể xác nhận thao tác, còn replay URL cần thêm credential có thể giải mã hoặc cơ chế token dẫn xuất từ secret cấu hình. v1 đề xuất producer điều phối phục hồi, tránh thêm kho bí mật có thể giải mã hoặc token history. `feed_url` chỉ có mặt trong response create/rotate.

Management dùng `application/problem+json` theo RFC 9457 với `type`, `title`, `status`, `code`, tùy chọn `detail` và `errors` có JSON Pointer. `401` kèm Bearer challenge. API key hợp lệ nhưng truy cập resource ngoài ownership trả cùng `404` như resource không tồn tại. `403` dành cho producer bị vô hiệu với key đã nhận diện. `413` dành cho request vượt byte limit. `422` bao gồm giới hạn cấu trúc, recurrence hoặc feed sau serialize. `429` và `503` có `Retry-After`. [RFC 9457](https://www.rfc-editor.org/rfc/rfc9457.html), [RFC 9110 §§11.6.1, 15.5–15.6](https://www.rfc-editor.org/rfc/rfc9110.html#section-11.6.1).

| HTTP | Mã lỗi ổn định |
| --- | --- |
| 400 | `invalid_request`, `invalid_cursor`, `invalid_revision` |
| 401 / 403 / 404 | `unauthorized`, `producer_disabled`, `not_found` |
| 409 | `external_id_conflict`, `event_identity_conflict`, `stale_cursor`, `revision_exhausted` |
| 412 / 428 | `revision_mismatch`, `revision_required` |
| 413 / 415 | `request_too_large`, `unsupported_media_type` |
| 422 | `invalid_calendar_data`, `unsupported_calendar_data`, `resource_limit`, `sequence_exhausted` |
| 429 / 500 / 503 | `rate_limited`, `internal_error`, `service_unavailable` |

`type` có dạng `urn:icsd:problem:<code>`. `errors` chỉ kèm vị trí khi có lỗi gắn với body. Producer có thể dùng status làm fallback khi gặp code mới.

## Feed API và bảo vệ credential

Mỗi API key dùng tối thiểu 256 bit entropy do CSPRNG sinh. YAML read-only chứa hash SHA-256 và producer ID, hỗ trợ nhiều key để rotate khi restart và từ chối hash hoặc producer ID trùng khi startup. Server lookup hash trong memory, rồi scope mọi truy vấn theo producer đã xác thực. Feed token sinh từ 32 byte CSPRNG, mã hóa Base64URL không padding thành 43 ký tự; kiểm tra decode canonical rồi hash SHA-256 của chuỗi token đã mã hóa. Hash token có UNIQUE. Base URL của feed lấy từ cấu hình, tách khỏi `Host` do client cung cấp. [RFC 4648 §§3.5, 5](https://www.rfc-editor.org/rfc/rfc4648.html#section-3.5).

Feed chỉ có GET và HEAD trên `/feeds/{token}.ics`. Từ chối token sai cú pháp, không tồn tại và đã thu hồi bằng cùng `404` và `Cache-Control: no-store`. Resolve token trước precondition. Một request bắt đầu sau khi rotate/delete commit phải thấy token cũ vô hiệu. Request đã chụp read snapshot hợp lệ trước commit có thể hoàn tất. Client và bản sao lưu có thể còn giữ dữ liệu đã lấy.

GET `200` trả `text/calendar; charset=utf-8`, `Content-Disposition: inline; filename="calendar.ics"`, strong ETag là SHA-256 bytes (dạng quoted hex), `Last-Modified` là HTTP-date ở lần gần nhất bytes đổi và `Cache-Control: private, no-cache`. HEAD trả các header tương ứng và body rỗng. Rotate giữ bytes, ETag và Last-Modified khi calendar data giữ nguyên. v1 dùng identity encoding để strong ETag đại diện đúng bytes. [RFC 9110 §§8.8, 9.3.2](https://www.rfc-editor.org/rfc/rfc9110.html#section-8.8), [RFC 9111 §5.2.2](https://www.rfc-editor.org/rfc/rfc9111.html#section-5.2.2).

Với token hợp lệ, áp dụng thứ tự HTTP precondition. If-Match dùng so sánh mạnh, If-Unmodified-Since được xét khi thiếu If-Match. Điều kiện này sai trả `412`. If-None-Match dùng so sánh yếu, hỗ trợ danh sách và `*`, ưu tiên hơn If-Modified-Since. Match trên GET/HEAD trả `304` với ETag, Last-Modified nếu phát, Date và Cache-Control, không body. Chỉ dùng date condition khi timestamp phân biệt được representation. Trong trường hợp hai thay đổi cùng giây hoặc clock rollback, đánh dấu date validator không đáng tin, bỏ qua date condition và dựa vào ETag. Giữ mốc thời gian cao nhất đã phát ngay cả qua restart, và chỉ bật lại date validator sau lần thay đổi bytes có timestamp lớn hơn mốc đó. Có thể bỏ Last-Modified khi date validator không đáng tin. Last-Modified khi phát không được muộn hơn Date. [RFC 9110 §§8.8.2, 13.1–13.2, 15.4.5](https://www.rfc-editor.org/rfc/rfc9110.html#section-13.2).

Rate limit theo IP và thêm budget cho request token không hợp lệ, cùng global concurrency limit. Dùng IP do proxy chuyển tiếp chỉ từ proxy tin cậy. Áp dụng request timeout, header/body limit theo listener, giới hạn calendar/feed và mức công việc recurrence. Proxy expose feed qua HTTPS và giữ management trong private network khi phù hợp. Log theo route template, request ID, producer/calendar ID khi có, status, latency, event count và error code. Áp dụng redaction ở cả app và proxy, gồm Authorization, raw URL path của feed, token và body lịch. Proxy giữ nguyên cache policy và hạn chế ghi query/path chứa bí mật. Khởi động lại theo cấu hình giữ nguyên dữ liệu đã commit. Khi restore snapshot cũ, phối hợp producer cập nhật token trước khi mở feed phục vụ lại vì hash trong backup có thể khác trạng thái thu hồi ở thời điểm sự cố.

## Kiểm chứng và các quyết định trước triển khai

[Bản nghiên cứu tiếng Anh](format-conformance.md) và [bộ mẫu JSON → ICS](../internal/calendar/testdata/calendar-conformance.json) ghi chi tiết các kết quả sau.

| Phần nghiên cứu | Kết quả |
| --- | --- |
| Validation | OpenAPI kiểm tra envelope và hình dạng tuple. Validator ngữ nghĩa kiểm tra property bắt buộc, cardinality, kiểu value và quan hệ giữa event. Ví dụ VEVENT thiếu DTSTART qua được schema nhưng dự kiến trả `422 invalid_calendar_data`. |
| Canonical equality | Đề xuất coi parameter đơn dạng chuỗi và mảng một phần tử là tương đương. Đề xuất bỏ RRULE default `INTERVAL=1` và `WKST=MO` khi chuẩn hóa. Giữ chế độ thời gian, TZID và đơn vị duration. |
| Timezone và recurrence | Fixture phủ giờ DST bị thiếu hoặc lặp, EXDATE loại occurrence đầu nhưng giữ DTSTART, ngoại lệ dời lịch giữ RECURRENCE-ID gốc, và RDATE PERIOD thay thời lượng. Thử nghiệm với `dateutil.rrule` 4.0.0 cho thấy giờ không tồn tại bị tính vào COUNT. Theo RFC, phải bỏ giờ đó và tiếp tục đếm đến đủ occurrence hợp lệ. Còn cần chốt phạm vi VTIMEZONE với recurrence vô hạn. |
| Đầu ra ICS và client | Các mẫu bytes ICS đã qua parser độc lập. Cần đo hành vi đăng ký feed rỗng, cập nhật cùng UID và xóa sự kiện cuối trên Google Calendar, Apple Calendar và Outlook. |

| Mục | Tiêu chí |
| --- | --- |
| Standards | Golden fixtures cho UTF-8 folding, CRLF, RFC 6868, X-property, all-day/exclusive end, UTC/floating/DST, RRULE/RDATE/EXDATE, exception, VALARM, empty VCALENDAR và no-op byte ổn định. Kiểm tra bằng parser độc lập. |
| API và dữ liệu | Chạy toàn bộ lifecycle và so OpenAPI. Thử tenant isolation, generic feed 404, lost response, snapshot lỗi rollback, snapshot sai thứ tự, rotate đồng thời, delete vs sync, recreate vs worker cũ, serialize lỗi/oversize và restart giữa write/read. |
| HTTP và vận hành | Xác minh GET/HEAD/304, validator cũ sau rotate, If-None-Match yếu, date collision, giới hạn request và proxy redaction. Thử backup và restore trước khi dùng thật. |
| Client subscription | Dùng Google Calendar, Apple Calendar và Outlook theo URL HTTPS. Ghi phiên bản/sản phẩm và thời gian poll. Thử đăng ký feed ban đầu rỗng, thêm event, sửa cùng UID, xóa một event rồi xóa event cuối, thêm lại event mới, all-day, DST và exception dời lịch. Theo dõi bằng cả request server và trạng thái client. Outlook ghi nhận lần cập nhật có thể trễ hơn 24 giờ. [Google Calendar Help](https://support.google.com/calendar/answer/37100?hl=en), [Apple Support](https://support.apple.com/en-us/102301), [Microsoft Support](https://support.microsoft.com/en-us/outlook/import-or-subscribe-to-a-calendar-in-outlook-com-or-outlook-on-the-web?ad=us&rs=en-us&ui=en-us). |
| Benchmark | Đo p50/p95/p99 GET 200, HEAD, 304 và snapshot, throughput với nhiều producer, CPU, RAM, DB/WAL bytes, write-lock wait và checkpoint. Ghi riêng lịch thường, lịch lớn, feed rỗng và burst từ shared IP. Dùng số đo để chốt giới hạn, driver và pool. |

Maintainer cần xác nhận profile tuple jCal và trường RFC bị giới hạn, quyền quản lý UID/VTIMEZONE của producer, precondition theo revision của calendar, phục hồi token bằng rotate và phạm vi compatibility của feed rỗng. Các giá trị cấu hình phụ thuộc benchmark gồm body/feed bytes, số event và số property, concurrency, recurrence work, rate limit và busy timeout. Backup retention và secure deletion phụ thuộc yêu cầu vận hành. Khi phát hành v1, thay đổi tương thích có thể thêm field response hoặc endpoint. Thay đổi nghĩa của field, identity, precondition hoặc loại bỏ field cần hợp đồng version mới. Các test client thực tế và benchmark là điều kiện chốt tương thích và giới hạn, thực hiện khi có service chạy được.

## Các quyết định triển khai để sau

Các phương án SQLite bên dưới dùng để đánh giá sau khi chốt hợp đồng dữ liệu. Yêu cầu quan sát được là dữ liệu canonical và feed tương ứng cùng có hiệu lực. Lỗi validation hoặc sinh feed giữ trạng thái đã commit trước đó. Bytes ICS và HTTP validators phải thuộc cùng trạng thái.

| Bảng | Ràng buộc dự kiến |
| --- | --- |
| `calendars` | PK `id`, UNIQUE `(producer_id, external_id)`, UNIQUE `feed_token_hash`. |
| `events` | PK `id`, FK `calendar_id` CASCADE, hai partial UNIQUE indexes `(calendar_id, uid) WHERE recurrence_key IS NULL` và `(calendar_id, uid, recurrence_key) WHERE recurrence_key IS NOT NULL`. Index `(calendar_id, id)` phục vụ list. |
| `calendar_feeds` | PK/FK `calendar_id` CASCADE, `revision`, BLOB content, ETag, modified timestamp, mốc date validator cao nhất và trạng thái an toàn của date validator. |

SQLite coi các giá trị NULL là khác nhau trong UNIQUE constraint, vì vậy một UNIQUE gộp cả recurrence key không đủ bảo vệ master. Dùng cùng một writer transaction cho structured state và feed revision. Trường quản lý được tách khỏi tuple canonical tránh lưu hai nguồn quyền hạn. [SQLite CREATE TABLE](https://sqlite.org/lang_createtable.html#uniqueconst), [SQLite Partial Indexes](https://sqlite.org/partialindex.html).

Một phương án cần đánh giá là đọc snapshot nhất quán cùng revision, chuẩn hóa và dựng feed mới ngoài write lock. Sau đó mở transaction ghi ngắn, kiểm tra lại ownership, resource và revision, rồi commit các row canonical và feed cùng nhau. Khi base state đổi, hủy candidate và trả kết quả precondition theo trạng thái mới. Ở rotate, cập nhật hash và revision của feed trong cùng transaction mà không sinh lại bytes. Khi lỗi serialize, vượt giới hạn hoặc lỗi SQLite, không publish candidate. Nếu đường đi ngoài lock phức tạp hơn khối lượng thực tế yêu cầu, phiên bản ban đầu có thể sinh trong một transaction sau khi đã đo thời gian giữ writer lock. [SQLite Transactions](https://sqlite.org/lang_transaction.html), [SQLite WAL](https://sqlite.org/wal.html).

Ứng viên cho đường đọc là tra index token và lấy validators theo một read snapshot. `304` và HEAD không cần lấy BLOB. Khi GET cần BLOB, đọc trong cùng snapshot với validators rồi kết thúc transaction trước khi gửi response để slow client không giữ checkpoint. Giới hạn kích thước feed và concurrency để chặn tăng bộ nhớ theo số lượt đọc cùng lúc.

Nếu dùng SQLite WAL, bật `foreign_keys=ON` trên mỗi connection và đánh giá `synchronous=FULL` để giảm rủi ro mất commit đã trả thành công sau mất điện. Đo FULL so với NORMAL, writer contention và thời gian chờ trước khi chọn pool, `busy_timeout` và checkpoint policy. Đặt database và WAL trên cùng volume filesystem cục bộ. Migration có version và chạy trước khi mở listener. Backup database đang chạy bằng SQLite Online Backup API hoặc cơ chế snapshot phù hợp, rồi kiểm tra restore. Hard delete logic không bảo đảm xóa vật lý khỏi backup, WAL hoặc trang chưa thu hồi. [SQLite PRAGMA](https://sqlite.org/pragma.html#pragma_synchronous), [SQLite WAL](https://sqlite.org/wal.html), [SQLite Online Backup API](https://sqlite.org/backup.html).

Với 10.000 lịch × 300 event, payload 1 KiB canonical và 512 B ICS mỗi event, cộng 30% overhead trên canonical, tổng mô hình là khoảng **5,15 GiB**. Tách chi phí WAL, backup, index thực tế và fragmentation khi đo. Ưu tiên `net/http` và thử SQLite driver theo footprint, chi phí CGO/container build, khả năng cấu hình theo connection và benchmark workload. [Go net/http](https://pkg.go.dev/net/http), [modernc.org/sqlite](https://pkg.go.dev/modernc.org/sqlite), [mattn/go-sqlite3](https://github.com/mattn/go-sqlite3).
