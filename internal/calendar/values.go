package calendar

import (
	"encoding/json"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

//nolint:misspell // RFC 5545 requires this spelling of the STATUS wire value.
const statusCancelled = "CANCELLED"

var enumToken = regexp.MustCompile(`^[A-Za-z0-9-]+$`)

var parameterEnums = map[string][]string{
	"related":  {"START", "END"},
	"rsvp":     {"TRUE", "FALSE"},
	"role":     {"CHAIR", "REQ-PARTICIPANT", "OPT-PARTICIPANT", "NON-PARTICIPANT"},
	"cutype":   {"INDIVIDUAL", "GROUP", "RESOURCE", "ROOM", "UNKNOWN"},
	"partstat": {"NEEDS-ACTION", "ACCEPTED", "DECLINED", "TENTATIVE", "DELEGATED"},
	"reltype":  {"PARENT", "CHILD", "SIBLING"},
	"feature":  {"AUDIO", "CHAT", "FEED", "MODERATOR", "PHONE", "SCREEN", "VIDEO"},
}

func enumParameter(name string) bool { return parameterEnums[name] != nil }

func validParameterEnum(name, value string) bool {
	if slices.Contains(parameterEnums[name], value) {
		return true
	}
	return name != "rsvp" && name != "related" && enumToken.MatchString(value)
}

func validPropertyValue(name, value string) bool {
	upper := strings.ToUpper(value)
	switch name {
	case "status":
		return slices.Contains([]string{"TENTATIVE", "CONFIRMED", statusCancelled}, upper)
	case "transp":
		return upper == "OPAQUE" || upper == "TRANSPARENT"
	case "class":
		return enumToken.MatchString(value)
	case "priority":
		return len(value) == 1 && value[0] >= '0' && value[0] <= '9'
	case "color":
		return slices.Contains(cssColorNames, strings.ToLower(value))
	default:
		return true
	}
}

var cssColorNames = strings.Fields(`
	aliceblue antiquewhite aqua aquamarine azure
	beige bisque black blanchedalmond blue blueviolet brown burlywood
	cadetblue chartreuse chocolate coral cornflowerblue cornsilk crimson cyan
	darkblue darkcyan darkgoldenrod darkgray darkgreen darkgrey darkkhaki
	darkmagenta darkolivegreen darkorange darkorchid darkred darksalmon
	darkseagreen darkslateblue darkslategray darkslategrey darkturquoise darkviolet
	deeppink deepskyblue dimgray dimgrey dodgerblue
	firebrick floralwhite forestgreen fuchsia
	gainsboro ghostwhite gold goldenrod gray green greenyellow grey
	honeydew hotpink
	indianred indigo ivory
	khaki
	lavender lavenderblush lawngreen lemonchiffon lightblue lightcoral
	lightcyan lightgoldenrodyellow lightgray lightgreen lightgrey lightpink
	lightsalmon lightseagreen lightskyblue lightslategray lightslategrey
	lightsteelblue lightyellow lime limegreen linen
	magenta maroon mediumaquamarine mediumblue mediumorchid mediumpurple
	mediumseagreen mediumslateblue mediumspringgreen mediumturquoise
	mediumvioletred midnightblue mintcream mistyrose moccasin
	navajowhite navy
	oldlace olive olivedrab orange orangered orchid
	palegoldenrod palegreen paleturquoise palevioletred papayawhip
	peachpuff peru pink plum powderblue purple
	rebeccapurple red rosybrown royalblue
	saddlebrown salmon sandybrown seagreen seashell sienna silver skyblue
	slateblue slategray slategrey snow springgreen steelblue
	tan teal thistle tomato turquoise
	violet
	wheat white whitesmoke
	yellow yellowgreen
`)

func canonicalPropertyValue(name, kind string, value any) (string, any, bool) {
	switch kind {
	case "float":
		if name == "geo" {
			return coordinate(value)
		}
		text, _, ok := decimal(value)
		return text, json.Number(text), ok
	case "period":
		return period(value)
	case "recur":
		return recurrenceValue(value)
	default:
		text, ok := canonicalValue(kind, value)
		return text, nil, ok
	}
}

func coordinate(value any) (string, any, bool) {
	parts, ok := value.([]any)
	if !ok || len(parts) != 2 {
		return "", nil, false
	}
	lat, latitude, latOK := decimal(parts[0])
	lon, longitude, lonOK := decimal(parts[1])
	if !latOK || !lonOK || latitude < -90 || latitude > 90 || longitude < -180 || longitude > 180 {
		return "", nil, false
	}
	return lat + ";" + lon, []any{json.Number(lat), json.Number(lon)}, true
}

func decimal(value any) (string, float64, bool) {
	number, ok := value.(json.Number)
	if !ok {
		return "", 0, false
	}
	parsed, err := number.Float64()
	if err != nil || math.IsInf(parsed, 0) || math.IsNaN(parsed) {
		return "", 0, false
	}
	return strconv.FormatFloat(parsed, 'f', -1, 64), parsed, true
}

func period(value any) (string, any, bool) {
	parts, ok := value.([]any)
	if !ok || len(parts) != 2 {
		return "", nil, false
	}
	start, startOK := canonicalValue("date-time", parts[0])
	if !startOK {
		return "", nil, false
	}
	end, endOK := canonicalValue("date-time", parts[1])
	if endOK && isUTC(start) == isUTC(end) && start < end {
		return start + "/" + end, []any{start, end}, true
	}
	duration, ok := canonicalValue("duration", parts[1])
	if !ok || !positiveDuration(duration) {
		return "", nil, false
	}
	return start + "/" + duration, []any{start, duration}, true
}

func firstPeriodValue(kind, value string) string {
	if kind == "period" {
		first, _, _ := strings.Cut(value, "/")
		return first
	}
	return value
}

func renderPeriod(value string) string {
	start, end, _ := strings.Cut(value, "/")
	if !strings.HasPrefix(end, "P") && !strings.HasPrefix(end, "+P") {
		end = basicTime.Replace(end)
	}
	return basicTime.Replace(start) + "/" + end
}

func offsetSeconds(value string) (int, bool) {
	if (len(value) != 6 && len(value) != 9) || (value[0] != '+' && value[0] != '-') || value[3] != ':' {
		return 0, false
	}
	hours, h := strconv.Atoi(value[1:3])
	minutes, m := strconv.Atoi(value[4:6])
	seconds := 0
	if len(value) == 9 {
		var err error
		seconds, err = strconv.Atoi(value[7:9])
		if err != nil || value[6] != ':' {
			return 0, false
		}
	}
	for i := 1; i < len(value); i++ {
		if i != 3 && i != 6 && (value[i] < '0' || value[i] > '9') {
			return 0, false
		}
	}
	offset := hours*3600 + minutes*60 + seconds
	if h != nil || m != nil || hours > 23 || minutes > 59 || seconds > 59 || (value[0] == '-' && offset == 0) {
		return 0, false
	}
	if value[0] == '-' {
		offset = -offset
	}
	return offset, true
}
