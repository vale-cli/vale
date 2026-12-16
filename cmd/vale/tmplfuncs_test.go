package main

import (
	"bytes"
	"testing"
	"text/template"
	"time"
)

// templateCases pair a template with what it prints. The output is what
// Sprig printed for it, which templates were written against.
var templateCases = []struct{ text, want string }{
	{`{{trim "  a  "}}|{{trimAll "$" "$5$"}}|{{trimPrefix "-" "-a"}}|{{trimSuffix "-" "a-"}}`, "a|5|a|a"},
	{`{{upper "a"}}{{lower "A"}}{{title "hello world"}}{{untitle "Hello World"}}`, "AaHello Worldhello world"},
	{`{{repeat 3 "ab"}}|{{substr 0 3 "hello"}}|{{substr -1 3 "hello"}}|{{substr 2 -1 "hello"}}|{{trunc 3 "hello"}}|{{trunc -3 "hello"}}|{{trunc 9 "hello"}}`, "ababab|hel|hel|llo|hel|llo|hello"},
	{`{{nospace "a b  c"}}|{{contains "a" "cat"}}|{{hasPrefix "c" "cat"}}|{{hasSuffix "c" "cat"}}`, "abc|true|true|false"},
	{`{{quote "a" 1 nil "b"}}|{{squote "a" 1}}|{{cat "a" 1 nil "b"}}|{{indent 2 "a\nb"}}|{{nindent 2 "a\nb"}}`, "\"a\" \"1\" \"b\"|'a' '1'|a 1 b|  a\n  b|\n  a\n  b"},
	{`{{replace "a" "b" "banana"}}|{{plural "one" "many" 1}}|{{plural "one" "many" 2}}|{{plural "one" "many" 0}}`, "bbnbnb|one|many|many"},
	{`{{snakecase "FirstName"}}|{{snakecase "HTTPServer"}}|{{snakecase "first name"}}|{{kebabcase "FirstName"}}|{{kebabcase "HTTPServer"}}|{{camelcase "http_server"}}|{{camelcase "first_name"}}`, "first_name|http_server|first_name|first-name|http-server|HttpServer|FirstName"},
	{`{{toString 5}}|{{toStrings (list 1 "a" 2.5)}}|{{join "," (list 1 "a" nil 2)}}|{{join "," "x"}}`, "5|[1 a 2.5]|1,a,2|x"},
	{`{{$s := split "," "a,b,c"}}{{$s._0}}{{$s._2}}|{{$n := splitn "," 2 "a,b,c"}}{{$n._1}}|{{splitList "," "a,b"}}|{{sortAlpha (list "b" "a" "c")}}`, "ac|b,c|[a b]|[a b c]"},
	{`{{regexMatch "^a" "ab"}}|{{regexFind "[0-9]+" "a12b3"}}|{{regexFindAll "[0-9]" "a1b2c3" -1}}|{{regexReplaceAll "a(x*)b" "-ab-axxb-" "${1}W"}}|{{regexReplaceAllLiteral "a" "banana" "$1"}}|{{regexSplit "z+" "pizza" -1}}|{{regexQuoteMeta "1.2"}}`, "true|12|[1 2 3]|-W-xxW-|b$1n$1n$1|[pi a]|1\\.2"},
	{`{{b64enc "hi"}}|{{b64dec "aGk="}}|{{sha1sum "a"}}|{{sha256sum "a"}}`, "aGk=|hi|86f7e437faa5a7fce15d1ddcb9eaeaea377667b8|ca978112ca1bbdcafac231b39a23dc4da786eff8147c4e72b9807785afee48bb"},
	{`{{add 1 2 3}}|{{add1 4}}|{{sub 5 2}}|{{mul 2 3 4}}|{{div 7 2}}|{{mod 7 2}}|{{max 1 5 3}}|{{min 4 1 3}}`, "6|5|3|24|3|1|5|1"},
	{`{{floor 1.7}}|{{ceil 1.2}}|{{round 1.2345 2}}|{{round 1.5 0}}|{{int "12"}}|{{int 3.9}}|{{int64 "7"}}|{{float64 "1.5"}}|{{atoi "9"}}|{{int true}}|{{add "2" 3.7}}`, "1|2|1.23|2|12|3|7|1.5|9|1|5"},
	{`{{until 4}}|{{until -3}}|{{untilStep 1 10 3}}|{{untilStep 5 0 -2}}|{{untilStep 0 5 0}}`, "[0 1 2 3]|[0 -1 -2]|[1 4 7]|[5 3 1]|[]"},
	{`{{default "d" ""}}|{{default "d" "x"}}|{{default 1 0}}|{{empty ""}}{{empty 0}}{{empty (list)}}{{empty "a"}}{{empty nil}}|{{coalesce 0 "" "z"}}|{{ternary "y" "n" true}}{{ternary "y" "n" false}}`, "d|x|1|truetruetruefalsetrue|z|yn"},
	{`{{toJson (dict "a" 1 "b" (list 1 2))}}|{{toPrettyJson (dict "a" "<b>")}}|{{toRawJson (dict "a" "<b>")}}|{{(fromJson "{\"a\": 3}").a}}`, "{\"a\":1,\"b\":[1,2]}|{\n  \"a\": \"\\u003cb\\u003e\"\n}|{\"a\":\"<b>\"}|3"},
	{`{{first (list 1 2 3)}}|{{last (list 1 2 3)}}|{{rest (list 1 2 3)}}|{{initial (list 1 2 3)}}|{{append (list 1) 2}}|{{prepend (list 1) 0}}|{{concat (list 1) (list 2 3)}}`, "1|3|[2 3]|[1 2]|[1 2]|[0 1]|[1 2 3]"},
	{`{{first (list)}}|{{last (list)}}|{{rest (list)}}|{{initial (list)}}`, "<no value>|<no value>|[]|[]"},
	{`{{reverse (list 1 2 3)}}|{{uniq (list 1 1 2)}}|{{has 2 (list 1 2)}}|{{has 9 (list 1 2)}}|{{without (list 1 2 3) 2}}|{{compact (list 0 1 "" "a")}}|{{slice (list 1 2 3 4) 1 3}}|{{slice (list 1 2 3) 1}}`, "[3 2 1]|[1 2]|true|false|[1 3]|[1 a]|[2 3]|[2 3]"},
	{`{{$d := dict "a" 1 "b" 2}}{{get $d "a"}}|{{get $d "z"}}|{{$_ := set $d "c" 3}}{{hasKey $d "c"}}|{{$_ := unset $d "a"}}{{hasKey $d "a"}}|{{keys $d | sortAlpha}}|{{len (values $d)}}`, "1||true|false|[b c]|2"},
	{`{{pluck "a" (dict "a" 1) (dict "a" 2) (dict "b" 3)}}|{{pick (dict "a" 1 "b" 2) "a"}}|{{omit (dict "a" 1 "b" 2) "a"}}|{{merge (dict "a" 1 "n" (dict "x" 1)) (dict "a" 2 "b" 3 "n" (dict "y" 2)) | toJson}}`, "[1 2]|map[a:1]|map[b:2]|{\"a\":1,\"b\":3,\"n\":{\"x\":1,\"y\":2}}"},
	{`{{kindOf "a"}}|{{kindOf (list)}}|{{kindOf (dict)}}|{{kindOf 1}}|{{kindIs "string" "a"}}|{{typeOf 1}}|{{typeOf (dict)}}|{{typeIs "int" 1}}|{{deepEqual (list 1) (list 1)}}`, "string|slice|map|int|true|int|map[string]interface {}|true|true"},
	{`{{dateInZone "2006-01-02 15:04" 0 "UTC"}}|{{toDate "2006-01-02" "2020-03-04" | date "Jan 2"}}|{{toDate "2006-01-02" "2020-03-04" | unixEpoch}}`, "1970-01-01 00:00|Mar 4|1583280000"},
	{`{{base "a/b.txt"}}|{{dir "a/b.txt"}}|{{ext "a/b.txt"}}|{{clean "a//b/../c"}}|{{isAbs "/a"}}|{{osBase "a/b.txt"}}`, "b.txt|a|.txt|a/c|true|b.txt"},
	{`{{semverCompare ">=1.2.0" "1.3.0"}}|{{semverCompare "^2" "1.3.0"}}|{{(semver "1.2.3").Minor}}`, "true|false|2"},
	{`{{trimall "$" "$5$"}}|{{swapcase "aB c"}}|{{initials "First Try now"}}|{{abbrev 5 "hello world"}}|{{abbrev 20 "hello"}}|{{sha512sum "a"}}`, "5|Ab C|FTn|he...|hello|1f40fc92da241694750979ee6cf582f2d5d7d28e18335de05abc54d0560e0f5302860c652bf08d560252aa5e74210546f369fbbbce8c12cfc7957b2652fe9a75"},
	{`{{wrap 10 "the quick brown fox jumps over"}}|{{wrapWith 5 "\t" "Hello World again"}}`, "the quick\nbrown fox\njumps over|Hello\tWorld\tagain"},
	{`{{addf 1.1 2.2}}|{{add1f 1.5}}|{{subf 5.5 2 1}}|{{mulf 1.5 2 2}}|{{divf 10 4}}|{{divf 1 3}}|{{maxf 1 2.5}}|{{minf 1 2.5}}|{{biggest 1 5 3}}|{{mulf 0.1 3}}`, "3.3|2.5|2.5|6|2.5|0.3333333333333333|2.5|1|5|0.3"},
	{`{{all 1 "a"}}{{all 1 ""}}{{any 0 ""}}{{any 0 "a"}}|{{tuple 1 2}}|{{chunk 2 (list 1 2 3 4 5)}}|{{chunk 3 (list)}}`, "truefalsefalsetrue|[1 2]|[[1 2] [3 4] [5]]|[]"},
	{`{{$d := dict "a" (dict "b" (dict "c" 5))}}{{dig "a" "b" "c" "no" $d}}|{{dig "a" "x" "c" "no" $d}}|{{dig "a" "b" "no" $d | toJson}}`, "5|no|{\"c\":5}"},
	{`{{mergeOverwrite (dict "a" 1 "n" (dict "x" 1)) (dict "a" 2 "b" 3 "n" (dict "y" 2)) | toJson}}`, "{\"a\":2,\"b\":3,\"n\":{\"x\":1,\"y\":2}}"},
	{`{{duration "3700"}}|{{toDate "2006-01-02" "2020-03-04" | dateModify "-36h" | date "Jan 2 15:04"}}|{{htmlDateInZone 0 "UTC"}}|{{date_in_zone "15:04" 0 "UTC"}}`, "1h1m40s|Mar 2 12:00|1970-01-01|00:00"},
	{`{{dict "a" 1 "b"}}`, "map[a:1 b:]"},
	{`{{quote 1.5 true}}|{{int64 "010"}}|{{int "0x10"}}|{{toString (list 1 2)}}`, "\"1.5\" \"true\"|8|16|[1 2]"},
}

func render(t *testing.T, text string) (string, error) {
	t.Helper()
	tm, err := template.New("t").Funcs(templateFuncs()).Funcs(funcs).Parse(text)
	if err != nil {
		t.Fatalf("%s: %v", text, err)
	}
	var b bytes.Buffer
	err = tm.Execute(&b, nil)
	return b.String(), err
}

func TestTemplateFuncs(t *testing.T) {
	local := time.Local
	time.Local = time.UTC
	defer func() { time.Local = local }()

	for _, c := range templateCases {
		got, _ := render(t, c.text)
		if got != c.want {
			t.Errorf("%s\n got: %q\nwant: %q", c.text, got, c.want)
		}
	}
}

func TestTemplateUUID(t *testing.T) {
	a, _ := render(t, `{{uuidv4}}`)
	b, _ := render(t, `{{uuidv4}}`)
	if len(a) != 36 || a[14] != '4' || a == b {
		t.Errorf("uuidv4 gave %q and %q", a, b)
	}
}

func TestTemplateFail(t *testing.T) {
	if _, err := render(t, `{{fail "stop"}}`); err == nil {
		t.Error("fail did not stop the template")
	}
}

// A template has no function that reads the environment or the network.
func TestTemplateFuncsStayInside(t *testing.T) {
	have := templateFuncs()
	for _, name := range []string{"env", "expandenv", "getHostByName"} {
		if _, found := have[name]; found {
			t.Errorf("%s is a template function", name)
		}
	}
}

// Vale's own functions win over a helper of the same name.
func TestTemplateFuncsKeepValeNames(t *testing.T) {
	have := templateFuncs()
	for name := range funcs {
		if _, found := have[name]; found {
			t.Errorf("%s is defined twice", name)
		}
	}
}
