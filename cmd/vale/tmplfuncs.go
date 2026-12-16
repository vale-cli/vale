package main

import (
	"bytes"
	"crypto/rand"
	"crypto/sha1" //nolint:gosec // a checksum for a template, not a secret
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"text/template"
	"time"
	"unicode"

	"github.com/Masterminds/semver/v3"
)

// templateFuncs are the functions an output template has beside Go's own
// and Vale's: strings, lists, dictionaries, arithmetic, dates, and JSON.
// Each has the name and the behavior of the Sprig function a template
// knows it by. None reads the environment, the network, or a file.
func templateFuncs() template.FuncMap {
	return template.FuncMap{
		// Strings.
		"trim":       strings.TrimSpace,
		"trimAll":    func(cut, s string) string { return strings.Trim(s, cut) },
		"trimPrefix": func(cut, s string) string { return strings.TrimPrefix(s, cut) },
		"trimSuffix": func(cut, s string) string { return strings.TrimSuffix(s, cut) },
		"upper":      strings.ToUpper,
		"lower":      strings.ToLower,
		"title":      strings.Title, //nolint:staticcheck // the behavior templates were written against
		"untitle":    untitle,
		"repeat":     func(n int, s string) string { return strings.Repeat(s, n) },
		"substr":     substr,
		"trunc":      trunc,
		"nospace":    nospace,
		"contains":   func(part, s string) bool { return strings.Contains(s, part) },
		"hasPrefix":  func(part, s string) bool { return strings.HasPrefix(s, part) },
		"hasSuffix":  func(part, s string) bool { return strings.HasSuffix(s, part) },
		"quote":      func(v ...any) string { return quoted(`%q`, v) },
		"squote":     func(v ...any) string { return quoted(`'%v'`, v) },
		"cat":        cat,
		"indent":     indent,
		"nindent":    func(n int, s string) string { return "\n" + indent(n, s) },
		"replace":    func(old, repl, s string) string { return strings.ReplaceAll(s, old, repl) },
		"plural":     plural,
		"snakecase":  func(s string) string { return strings.Join(caseWords(s), "_") },
		"kebabcase":  func(s string) string { return strings.Join(caseWords(s), "-") },
		"camelcase":  camelcase,
		"toString":   strval,
		"toStrings":  strslice,
		"join":       func(sep string, v any) string { return strings.Join(strslice(v), sep) },
		"split":      split,
		"splitn":     splitn,
		"splitList":  func(sep, s string) []string { return strings.Split(s, sep) },
		"sortAlpha":  sortAlpha,
		"trimall":    func(cut, s string) string { return strings.Trim(s, cut) },
		"swapcase":   swapcase,
		"initials":   initials,
		"abbrev":     abbrev,
		"wrap":       func(width int, s string) string { return wrapWith(width, "\n", s) },
		"wrapWith":   wrapWith,

		"regexMatch":             func(re, s string) bool { ok, _ := regexp.MatchString(re, s); return ok },
		"regexFind":              func(re, s string) string { return regexp.MustCompile(re).FindString(s) },
		"regexFindAll":           func(re, s string, n int) []string { return regexp.MustCompile(re).FindAllString(s, n) },
		"regexReplaceAll":        func(re, s, repl string) string { return regexp.MustCompile(re).ReplaceAllString(s, repl) },
		"regexReplaceAllLiteral": func(re, s, repl string) string { return regexp.MustCompile(re).ReplaceAllLiteralString(s, repl) },
		"regexSplit":             func(re, s string, n int) []string { return regexp.MustCompile(re).Split(s, n) },
		"regexQuoteMeta":         regexp.QuoteMeta,

		"b64enc":    func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) },
		"b64dec":    b64dec,
		"sha1sum":   func(s string) string { h := sha1.Sum([]byte(s)); return hex.EncodeToString(h[:]) }, //nolint:gosec // as above
		"sha256sum": func(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) },
		"sha512sum": func(s string) string { h := sha512.Sum512([]byte(s)); return hex.EncodeToString(h[:]) },
		"uuidv4":    uuidv4,

		// Numbers.
		"add":   func(v ...any) int64 { return fold(v, 0, func(a, b int64) int64 { return a + b }) },
		"add1":  func(v any) int64 { return toInt64(v) + 1 },
		"sub":   func(a, b any) int64 { return toInt64(a) - toInt64(b) },
		"mul":   func(a any, v ...any) int64 { return fold(v, toInt64(a), func(a, b int64) int64 { return a * b }) },
		"div":   func(a, b any) int64 { return toInt64(a) / toInt64(b) },
		"mod":   func(a, b any) int64 { return toInt64(a) % toInt64(b) },
		"max":   func(a any, v ...any) int64 { return fold(v, toInt64(a), func(a, b int64) int64 { return max(a, b) }) },
		"min":   func(a any, v ...any) int64 { return fold(v, toInt64(a), func(a, b int64) int64 { return min(a, b) }) },
		"addf":  func(v ...any) float64 { return foldf(v, 0, func(a, b float64) float64 { return a + b }) },
		"add1f": func(v any) float64 { return exact(toFloat64(v) + 1) },
		"subf": func(a any, v ...any) float64 {
			return foldf(v, toFloat64(a), func(a, b float64) float64 { return a - b })
		},
		"mulf": func(a any, v ...any) float64 {
			return foldf(v, toFloat64(a), func(a, b float64) float64 { return a * b })
		},
		"divf":      divf,
		"maxf":      func(a any, v ...any) float64 { return foldf(v, toFloat64(a), math.Max) },
		"minf":      func(a any, v ...any) float64 { return foldf(v, toFloat64(a), math.Min) },
		"biggest":   func(a any, v ...any) int64 { return fold(v, toInt64(a), func(a, b int64) int64 { return max(a, b) }) },
		"floor":     func(v any) float64 { return math.Floor(toFloat64(v)) },
		"ceil":      func(v any) float64 { return math.Ceil(toFloat64(v)) },
		"round":     round,
		"int":       func(v any) int { return int(toInt64(v)) },
		"int64":     toInt64,
		"float64":   toFloat64,
		"atoi":      func(s string) int { n, _ := strconv.Atoi(s); return n },
		"until":     func(n int) []int { return untilStep(0, n, sign(n)) },
		"untilStep": untilStep,

		// Defaults and JSON.
		"default":      func(d any, given ...any) any { return first(given, d) },
		"empty":        empty,
		"coalesce":     func(v ...any) any { return first(v, nil) },
		"ternary":      ternary,
		"all":          func(v ...any) bool { return !slices.ContainsFunc(v, empty) },
		"any":          func(v ...any) bool { return first(v, nil) != nil },
		"toJson":       func(v any) string { out, _ := json.Marshal(v); return string(out) },
		"toPrettyJson": func(v any) string { out, _ := json.MarshalIndent(v, "", "  "); return string(out) },
		"toRawJson":    toRawJSON,
		"fromJson":     func(s string) any { var out any; _ = json.Unmarshal([]byte(s), &out); return out },
		"fail":         func(msg string) (string, error) { return "", errors.New(msg) },

		// Lists.
		"tuple":   func(v ...any) []any { return v },
		"chunk":   chunk,
		"list":    func(v ...any) []any { return v },
		"first":   func(l any) any { return at(l, 0, 1) },
		"last":    func(l any) any { return at(l, -1, 1) },
		"rest":    func(l any) []any { return part(l, 1, 0) },
		"initial": func(l any) []any { return part(l, 0, 1) },
		"append":  func(l any, v any) []any { return append(items(l), v) },
		"push":    func(l any, v any) []any { return append(items(l), v) },
		"prepend": func(l any, v any) []any { return append([]any{v}, items(l)...) },
		"concat":  concat,
		"reverse": reverse,
		"uniq":    uniq,
		"has":     func(needle, l any) bool { return in(items(l), needle) },
		"without": without,
		"compact": compact,
		"slice":   slice,

		// Dictionaries.
		"dict":   dict,
		"get":    orEmpty,
		"set":    func(d map[string]any, key string, v any) map[string]any { d[key] = v; return d },
		"unset":  func(d map[string]any, key string) map[string]any { delete(d, key); return d },
		"hasKey": func(d map[string]any, key string) bool { _, ok := d[key]; return ok },
		"keys":   keys,
		"values": values,
		"pluck":  pluck,
		"pick":   pick,
		"omit":   omit,
		"merge":  merge,
		"dig":    dig,

		"mergeOverwrite": mergeOverwrite,

		// Types.
		"kindOf":    kindOf,
		"kindIs":    func(kind string, v any) bool { return kind == kindOf(v) },
		"typeOf":    func(v any) string { return fmt.Sprintf("%T", v) },
		"typeIs":    func(name string, v any) bool { return name == fmt.Sprintf("%T", v) },
		"deepEqual": reflect.DeepEqual,

		// Dates.
		"now":        time.Now,
		"date":       func(layout string, v any) string { return dateInZone(layout, v, "Local") },
		"dateInZone": dateInZone,
		"htmlDate":   func(v any) string { return dateInZone("2006-01-02", v, "Local") },
		"toDate":     func(layout, s string) time.Time { t, _ := time.ParseInLocation(layout, s, time.Local); return t },
		"unixEpoch":  func(t time.Time) string { return strconv.FormatInt(t.Unix(), 10) },
		"ago":        ago,
		"duration":   func(sec any) string { return (time.Duration(toInt64(sec)) * time.Second).String() },
		"dateModify": dateModify,

		"date_modify":    dateModify,
		"date_in_zone":   dateInZone,
		"htmlDateInZone": func(v any, zone string) string { return dateInZone("2006-01-02", v, zone) },

		// Paths, as text.
		"base":  path.Base,
		"dir":   path.Dir,
		"ext":   path.Ext,
		"clean": path.Clean,
		"isAbs": path.IsAbs,

		"osBase":  filepath.Base,
		"osDir":   filepath.Dir,
		"osExt":   filepath.Ext,
		"osClean": filepath.Clean,
		"osIsAbs": filepath.IsAbs,

		// Versions.
		"semver":        semver.NewVersion,
		"semverCompare": semverCompare,
	}
}

func strval(v any) string {
	switch v := v.(type) {
	case string:
		return v
	case []byte:
		return string(v)
	case error:
		return v.Error()
	case fmt.Stringer:
		return v.String()
	default:
		return fmt.Sprintf("%v", v)
	}
}

func strslice(v any) []string {
	switch v := v.(type) {
	case []string:
		return v
	case nil:
		return []string{}
	}
	if k := reflect.ValueOf(v).Kind(); k != reflect.Slice && k != reflect.Array {
		return []string{strval(v)}
	}
	out := []string{}
	for _, e := range items(v) {
		if e != nil {
			out = append(out, strval(e))
		}
	}
	return out
}

func toFloat64(v any) float64 {
	if s, isString := v.(string); isString {
		f, _ := strconv.ParseFloat(s, 64)
		return f
	}
	r := reflect.Indirect(reflect.ValueOf(v))
	switch {
	case r.CanInt():
		return float64(r.Int())
	case r.CanUint():
		return float64(r.Uint())
	case r.CanFloat():
		return r.Float()
	case r.Kind() == reflect.Bool && r.Bool():
		return 1
	}
	return 0
}

func toInt64(v any) int64 {
	if s, isString := v.(string); isString {
		n, err := strconv.ParseInt(s, 0, 64)
		if err != nil {
			return 0
		}
		return n
	}
	r := reflect.Indirect(reflect.ValueOf(v))
	switch {
	case r.CanInt():
		return r.Int()
	case r.CanUint():
		return int64(r.Uint()) //nolint:gosec // a template's number
	case r.CanFloat():
		return int64(r.Float())
	case r.Kind() == reflect.Bool && r.Bool():
		return 1
	}
	return 0
}

func fold(v []any, start int64, f func(a, b int64) int64) int64 {
	for _, e := range v {
		start = f(start, toInt64(e))
	}
	return start
}

func sign(n int) int {
	if n < 0 {
		return -1
	}
	return 1
}

func untilStep(start, stop, step int) []int {
	out := []int{}
	if step == 0 || (stop < start && step > 0) || (stop > start && step < 0) {
		return out
	}
	for i := start; (step > 0 && i < stop) || (step < 0 && i > stop); i += step {
		out = append(out, i)
	}
	return out
}

func round(v any, places int, on ...float64) float64 {
	half := .5
	if len(on) > 0 {
		half = on[0]
	}
	pow := math.Pow(10, float64(places))
	whole, frac := math.Modf(pow * toFloat64(v))
	if frac >= half {
		whole++
	}
	return whole / pow
}

// untitle gives each word a lowercase first letter.
func untitle(s string) string {
	start := true
	return strings.Map(func(r rune) rune {
		was := start
		start = unicode.IsSpace(r)
		if was {
			return unicode.ToLower(r)
		}
		return r
	}, s)
}

func substr(start, end int, s string) string {
	switch {
	case start < 0:
		return s[:end]
	case end < 0 || end > len(s):
		return s[start:]
	}
	return s[start:end]
}

func trunc(n int, s string) string {
	switch {
	case n < 0 && len(s)+n > 0:
		return s[len(s)+n:]
	case n >= 0 && len(s) > n:
		return s[:n]
	}
	return s
}

func nospace(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
}

func quoted(verb string, v []any) string {
	out := make([]string, 0, len(v))
	for _, e := range v {
		if e != nil {
			if verb == `%q` {
				e = strval(e)
			}
			out = append(out, fmt.Sprintf(verb, e))
		}
	}
	return strings.Join(out, " ")
}

func cat(v ...any) string {
	out := make([]string, 0, len(v))
	for _, e := range v {
		if e != nil {
			out = append(out, fmt.Sprintf("%v", e))
		}
	}
	return strings.TrimSpace(strings.Join(out, " "))
}

func indent(n int, s string) string {
	pad := strings.Repeat(" ", n)
	return pad + strings.ReplaceAll(s, "\n", "\n"+pad)
}

func plural(one, many string, count int) string {
	if count == 1 {
		return one
	}
	return many
}

// caseWords are the words of an identifier, in lowercase: "fooBar",
// "foo_bar", "foo-bar" and "Foo Bar" are each "foo" and "bar".
func caseWords(s string) []string {
	var words []string
	var word []rune
	flush := func() {
		if len(word) > 0 {
			words = append(words, strings.ToLower(string(word)))
			word = word[:0]
		}
	}
	runes := []rune(s)
	for i, r := range runes {
		switch {
		case r == '_' || r == '-' || r == '.' || unicode.IsSpace(r):
			flush()
			continue
		case unicode.IsUpper(r) && i > 0:
			prev := runes[i-1]
			next := i+1 < len(runes) && unicode.IsLower(runes[i+1])
			if unicode.IsLower(prev) || unicode.IsDigit(prev) || (unicode.IsUpper(prev) && next) {
				flush()
			}
		}
		word = append(word, r)
	}
	flush()
	return words
}

func camelcase(s string) string {
	var out strings.Builder
	for _, w := range caseWords(s) {
		r := []rune(w)
		out.WriteString(string(unicode.ToUpper(r[0])) + string(r[1:]))
	}
	return out.String()
}

func split(sep, s string) map[string]string {
	return numbered(strings.Split(s, sep))
}

func splitn(sep string, n int, s string) map[string]string {
	return numbered(strings.SplitN(s, sep, n))
}

func numbered(parts []string) map[string]string {
	out := make(map[string]string, len(parts))
	for i, p := range parts {
		out["_"+strconv.Itoa(i)] = p
	}
	return out
}

func sortAlpha(v any) []string {
	if k := reflect.Indirect(reflect.ValueOf(v)).Kind(); k != reflect.Slice && k != reflect.Array {
		return []string{strval(v)}
	}
	out := append([]string{}, strslice(v)...)
	sort.Strings(out)
	return out
}

func b64dec(s string) string {
	out, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return err.Error()
	}
	return string(out)
}

func uuidv4() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func empty(v any) bool {
	r := reflect.ValueOf(v)
	if !r.IsValid() {
		return true
	}
	k := r.Kind()
	switch {
	case k == reflect.Array || k == reflect.Slice || k == reflect.Map || k == reflect.String:
		return r.Len() == 0
	case k == reflect.Bool:
		return !r.Bool()
	case r.CanComplex():
		return r.Complex() == 0
	case k == reflect.Interface || k == reflect.Pointer:
		return r.IsNil()
	case r.CanInt():
		return r.Int() == 0
	case r.CanUint():
		return r.Uint() == 0
	case r.CanFloat():
		return r.Float() == 0
	}
	return false
}

// first is the first of v that is not empty, or d.
func first(v []any, d any) any {
	for _, e := range v {
		if !empty(e) {
			return e
		}
	}
	return d
}

func ternary(yes, no any, cond bool) any {
	if cond {
		return yes
	}
	return no
}

func toRawJSON(v any) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
	return strings.TrimSuffix(buf.String(), "\n")
}

// items is a list of any type as a list of values. What is not a list is
// no items.
func items(l any) []any {
	if l, isList := l.([]any); isList {
		return l
	}
	r := reflect.ValueOf(l)
	if !r.IsValid() || (r.Kind() != reflect.Slice && r.Kind() != reflect.Array) {
		return nil
	}
	out := make([]any, r.Len())
	for i := range out {
		out[i] = r.Index(i).Interface()
	}
	return out
}

// at is one item of a list, counted from the end when i is negative, or
// nil for a list shorter than need.
func at(l any, i, need int) any {
	all := items(l)
	if len(all) < need {
		return nil
	}
	if i < 0 {
		i += len(all)
	}
	return all[i]
}

// part is a list without its first `head` and last `tail` items.
func part(l any, head, tail int) []any {
	all := items(l)
	if len(all) == 0 {
		return nil
	}
	return all[head : len(all)-tail]
}

func concat(lists ...any) []any {
	out := []any{}
	for _, l := range lists {
		out = append(out, items(l)...)
	}
	return out
}

func reverse(l any) []any {
	all := items(l)
	out := make([]any, len(all))
	for i, e := range all {
		out[len(all)-1-i] = e
	}
	return out
}

func in(l []any, needle any) bool {
	for _, e := range l {
		if reflect.DeepEqual(e, needle) {
			return true
		}
	}
	return false
}

func uniq(l any) []any {
	out := []any{}
	for _, e := range items(l) {
		if !in(out, e) {
			out = append(out, e)
		}
	}
	return out
}

func without(l any, omit ...any) []any {
	out := []any{}
	for _, e := range items(l) {
		if !in(omit, e) {
			out = append(out, e)
		}
	}
	return out
}

func compact(l any) []any {
	out := []any{}
	for _, e := range items(l) {
		if !empty(e) {
			out = append(out, e)
		}
	}
	return out
}

func slice(l any, bounds ...any) any {
	all := items(l)
	if all == nil {
		return nil
	}
	lo, hi := 0, len(all)
	if len(bounds) > 0 {
		lo = int(toInt64(bounds[0]))
	}
	if len(bounds) > 1 {
		hi = int(toInt64(bounds[1]))
	}
	return all[lo:hi]
}

func dict(v ...any) map[string]any {
	out := map[string]any{}
	for i := 0; i < len(v); i += 2 {
		key := strval(v[i])
		if i+1 >= len(v) {
			out[key] = ""
			continue
		}
		out[key] = v[i+1]
	}
	return out
}

func orEmpty(d map[string]any, key string) any {
	if v, ok := d[key]; ok {
		return v
	}
	return ""
}

func keys(dicts ...map[string]any) []string {
	out := []string{}
	for _, d := range dicts {
		for k := range d {
			out = append(out, k)
		}
	}
	return out
}

func values(d map[string]any) []any {
	out := []any{}
	for _, v := range d {
		out = append(out, v)
	}
	return out
}

func pluck(key string, dicts ...map[string]any) []any {
	out := []any{}
	for _, d := range dicts {
		if v, ok := d[key]; ok {
			out = append(out, v)
		}
	}
	return out
}

func pick(d map[string]any, keys ...string) map[string]any {
	out := map[string]any{}
	for _, k := range keys {
		if v, ok := d[k]; ok {
			out[k] = v
		}
	}
	return out
}

func omit(d map[string]any, keys ...string) map[string]any {
	out := map[string]any{}
	for k, v := range d {
		if !in(items(keys), k) {
			out[k] = v
		}
	}
	return out
}

// merge fills dst with what the others have and it does not, dictionary
// inside dictionary. A value dst already has stays.
func merge(dst map[string]any, srcs ...map[string]any) map[string]any {
	for _, src := range srcs {
		for k, v := range src {
			have, ok := dst[k]
			a, aDict := have.(map[string]any)
			b, bDict := v.(map[string]any)
			switch {
			case ok && aDict && bDict:
				merge(a, b)
			case !ok || empty(have):
				dst[k] = v
			}
		}
	}
	return dst
}

func kindOf(v any) string {
	return reflect.ValueOf(v).Kind().String()
}

func dateInZone(layout string, v any, zone string) string {
	var t time.Time
	switch v := v.(type) {
	case time.Time:
		t = v
	case *time.Time:
		t = *v
	case int64:
		t = time.Unix(v, 0)
	case int:
		t = time.Unix(int64(v), 0)
	case int32:
		t = time.Unix(int64(v), 0)
	default:
		t = time.Now()
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		loc, _ = time.LoadLocation("UTC")
	}
	return t.In(loc).Format(layout)
}

func ago(v any) string {
	var t time.Time
	switch v := v.(type) {
	case time.Time:
		t = v
	case int64:
		t = time.Unix(v, 0)
	case int:
		t = time.Unix(int64(v), 0)
	default:
		t = time.Now()
	}
	return time.Since(t).Round(time.Second).String()
}

func semverCompare(constraint, version string) (bool, error) {
	c, err := semver.NewConstraint(constraint)
	if err != nil {
		return false, err
	}
	v, err := semver.NewVersion(version)
	if err != nil {
		return false, err
	}
	return c.Check(v), nil
}

// exact drops the error binary arithmetic leaves in a decimal: 1.1 and
// 2.2 make 3.3.
func exact(f float64) float64 {
	out, err := strconv.ParseFloat(strconv.FormatFloat(f, 'g', 15, 64), 64)
	if err != nil {
		return f
	}
	return out
}

func foldf(v []any, start float64, f func(a, b float64) float64) float64 {
	for _, e := range v {
		start = exact(f(start, toFloat64(e)))
	}
	return start
}

func swapcase(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsUpper(r) {
			return unicode.ToLower(r)
		}
		return unicode.ToUpper(r)
	}, s)
}

func initials(s string) string {
	var out []rune
	start := true
	for _, r := range s {
		if start && !unicode.IsSpace(r) {
			out = append(out, r)
		}
		start = unicode.IsSpace(r)
	}
	return string(out)
}

// abbrev cuts s to width, the last three characters an ellipsis.
func abbrev(width int, s string) string {
	r := []rune(s)
	if width < 4 || len(r) <= width {
		return s
	}
	return string(r[:width-3]) + "..."
}

// wrapWith breaks s between words so that no line is longer than width,
// where a word allows it.
func wrapWith(width int, sep, s string) string {
	if width < 1 {
		width = 1
	}
	var lines []string
	line := ""
	for _, word := range strings.Fields(s) {
		switch {
		case line == "":
			line = word
		case len([]rune(line))+1+len([]rune(word)) > width:
			lines = append(lines, line)
			line = word
		default:
			line += " " + word
		}
	}
	return strings.Join(append(lines, line), sep)
}

func chunk(size int, l any) [][]any {
	out := [][]any{}
	if size < 1 {
		return out
	}
	all := items(l)
	for size < len(all) {
		out = append(out, all[:size])
		all = all[size:]
	}
	if len(all) > 0 {
		out = append(out, all)
	}
	return out
}

// dig is the value at a path of keys: `dig "a" "b" "none" $dict`.
func dig(v ...any) (any, error) {
	if len(v) < 3 {
		return nil, errors.New("dig needs at least three arguments")
	}
	d, isDict := v[len(v)-1].(map[string]any)
	if !isDict {
		return nil, errors.New("dig reads a dictionary")
	}
	fallback := v[len(v)-2]
	for i, k := range v[:len(v)-2] {
		step, found := d[strval(k)]
		if !found {
			return fallback, nil
		}
		if i == len(v)-3 {
			return step, nil
		}
		if d, isDict = step.(map[string]any); !isDict {
			return fallback, nil
		}
	}
	return fallback, nil
}

// mergeOverwrite is merge with the later dictionary's value kept.
func mergeOverwrite(dst map[string]any, srcs ...map[string]any) map[string]any {
	for _, src := range srcs {
		for k, v := range src {
			a, aDict := dst[k].(map[string]any)
			b, bDict := v.(map[string]any)
			if aDict && bDict {
				mergeOverwrite(a, b)
				continue
			}
			dst[k] = v
		}
	}
	return dst
}

func dateModify(by string, t time.Time) time.Time {
	d, err := time.ParseDuration(by)
	if err != nil {
		return t
	}
	return t.Add(d)
}

func divf(a any, v ...any) float64 {
	out := toFloat64(a)
	for _, e := range v {
		out /= toFloat64(e)
	}
	return out
}
