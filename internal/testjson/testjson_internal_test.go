package testjson

import (
	"encoding/json"
	"testing"
)

var eventLines = []string{
	`{"Time":"2026-12-09T05:27:52.123456789Z","Action":"start","Package":"example.com/m/a"}`,
	`{"Time":"2026-12-09T05:27:52.1Z","Action":"run","Package":"example.com/m/a","Test":"TestOne"}`,
	`{"Time":"2026-12-09T05:27:52.1Z","Action":"output","Package":"example.com/m/a","Test":"TestOne","Output":"=== RUN   TestOne\n"}`,
	`{"Time":"2026-12-09T05:27:52.1Z","Action":"output","Package":"example.com/m/a","Test":"TestOne","Output":"    a_test.go:9: got \u003cnil\u003e \u0026 \"quoted\" \\ tab\there é ✓\n"}`,
	`{"Time":"2026-12-09T05:27:52.1Z","Action":"pass","Package":"example.com/m/a","Test":"TestOne","Elapsed":0.01}`,
	`{"Time":"2026-12-09T05:27:52.1Z","Action":"pass","Package":"example.com/m/a","Test":"TestOne/sub_case","Elapsed":1.5e-3}`,
	`{"Time":"2026-12-09T05:27:52.1Z","Action":"output","Package":"example.com/m/a","Output":"ok  \texample.com/m/a\t(cached)\n"}`,
	`{"Time":"2026-12-09T05:27:52.1Z","Action":"pass","Package":"example.com/m/a","Elapsed":0}`,
	`{"ImportPath":"example.com/m/b [example.com/m/b.test]","Action":"build-output","Output":"b_test.go:3:1: syntax error\n"}`,
	`{"ImportPath":"example.com/m/b [example.com/m/b.test]","Action":"build-fail"}`,
	`{"Time":"2026-12-09T05:27:52.1Z","Action":"fail","Package":"example.com/m/b","Elapsed":0,"FailedBuild":"example.com/m/b [example.com/m/b.test]"}`,
	`{"Time":"2026-12-09T05:27:52.1Z","Action":"skip","Package":"example.com/m/c","Elapsed":0}`,
	` { "Action" : "pass" , "Package" : "p" , "Elapsed" : -0.5E+2 } `,
	`{}`,
}

var leftToUnmarshal = []string{
	`{"Action":"pass","Action":"fail"}`,
	`{"action":"pass"}`,
	`{"Import_Path":"p"}`,
	`{"Action":null}`,
	`{"Elapsed":"1"}`,
	`{"Elapsed":null}`,
	`{"Output":"\ud83d\ude00"}`,
	`{"Output":"\udc00"}`,
	`{"Output":"\u12"}`,
	`{"Output":"a` + "\x01" + `b"}`,
	`{"Output":"` + "\xff" + `"}`,
	`{"Extra":{"a":1}}`,
	`{"Extra":[1]}`,
	`{"Time":"a","Time":"b"}`,
	`{"Action":"pass",}`,
	`{"Action":"pass"} x`,
	`{"Elapsed":01}`,
	`{"Elapsed":1.}`,
	`{"\u0041ction":"pass"}`,
	`{"Actión":"pass"}`,
	`[1]`,
}

func TestDecodeTakesEveryLineGoTestWritesAsUnmarshalWould(t *testing.T) {
	d := NewDecoder()
	for _, line := range eventLines {
		var got Event
		if !d.decode([]byte(line), &got) {
			t.Fatalf("the fast decoder left %s to json.Unmarshal, want it decoded", line)
		}
		assertSameEvent(t, []byte(line), got)
	}
}

func TestDecodeLeavesAnythingUnusualToUnmarshal(t *testing.T) {
	d := NewDecoder()
	for _, line := range leftToUnmarshal {
		var got Event
		if d.decode([]byte(line), &got) {
			t.Fatalf("the fast decoder took %s, want it left to json.Unmarshal", line)
		}
	}
}

func FuzzDecodeMatchesUnmarshal(f *testing.F) {
	for _, line := range append(append([]string(nil), eventLines...), leftToUnmarshal...) {
		f.Add([]byte(line))
	}
	f.Fuzz(func(t *testing.T, line []byte) {
		var got Event
		if NewDecoder().decode(line, &got) {
			assertSameEvent(t, line, got)
		}
	})
}

func assertSameEvent(t *testing.T, line []byte, got Event) {
	t.Helper()
	var want Event
	if err := json.Unmarshal(line, &want); err != nil {
		t.Fatalf("the fast decoder took %q, which json.Unmarshal refuses: %v", line, err)
	}
	gt, gok := got.Seconds()
	wt, wok := want.Seconds()
	ga, gaok := got.When()
	wa, waok := want.When()
	same := got.Action == want.Action && got.Package == want.Package && got.ImportPath == want.ImportPath && got.Test == want.Test &&
		got.Output == want.Output && got.FailedBuild == want.FailedBuild && gok == wok && (gt == nil) == (wt == nil) &&
		(gt == nil || *gt == *wt) && gaok == waok && ga.Equal(wa)
	if !same {
		t.Fatalf("line %q: fast decoder %+v, json.Unmarshal %+v", line, got, want)
	}
}
