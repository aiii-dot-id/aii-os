package interaction

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// THE KIT'S WIRE IS HELD (B9). A plugin built with the kit reads the history
// through a version 1 reader that refuses any member it does not know. On
// 2026-11-05 the store began writing four members on every work change
// (promise, resumes_on, under, met), and nothing in the host noticed: for four
// days every kit-built plugin's read of a history with a wait in it failed,
// until Planning 0.9.1 failed on a live identity (66913c97, 2026-11-08). The rule: a
// member on a type served to plugins enters with a kit release that decodes it
// (a line in testdata/kit_v1_members.txt, copied from that kit), or Served
// takes it out, in the same commit. This guard holds every member a page or a
// detail read can carry against that list.

// kitChild names, for a member of a kit type, the kit type of the object it
// holds. A member not named here holds a value the guard does not descend:
// a scalar, or an open map the kit reads as raw JSON (a record's annotations,
// an annotation's payload).
var kitChild = map[string]map[string]string{
	"InteractionPage":          {"filter": "InteractionFilter", "rows": "InteractionRecord"},
	"InteractionRecord":        {"source": "InteractionSource", "details": "InteractionDetails", "deliveries": "InteractionDelivery", "content_ref": "InteractionContentRef"},
	"InteractionDetails":       {"project": "InteractionProjectChange", "work": "InteractionWorkChange", "annotation": "InteractionAnnotationData", "grade": "InteractionGrade"},
	"InteractionProjectChange": {"before": "InteractionProjectContract", "after": "InteractionProjectContract"},
}

func kitMembers(t *testing.T) (rev string, members map[string]map[string]bool) {
	t.Helper()
	f, err := os.Open("testdata/kit_v1_members.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	members = map[string]map[string]bool{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		typ, member, ok := strings.Cut(line, " ")
		if !ok {
			t.Fatalf("kit_v1_members.txt: %q is not a type and a member", line)
		}
		if typ == "kit" {
			rev = member
			continue
		}
		if members[typ] == nil {
			members[typ] = map[string]bool{}
		}
		members[typ][member] = true
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if rev == "" || len(members) == 0 {
		t.Fatal("kit_v1_members.txt names no kit revision or no members")
	}
	return rev, members
}

// fill sets every member a value can carry on the wire, so that whatever a
// type can serve is served: a pointer is allocated, a string is "x", a number
// is 1, a slice and a map hold one element, raw JSON is a number.
func fill(v reflect.Value) {
	switch v.Kind() {
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		fill(v.Elem())
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			f := v.Type().Field(i)
			if f.IsExported() && f.Tag.Get("json") != "-" {
				fill(v.Field(i))
			}
		}
	case reflect.String:
		v.SetString("x")
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		v.SetInt(1)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		v.SetUint(1)
	case reflect.Slice:
		if v.Type() == reflect.TypeOf(json.RawMessage(nil)) {
			v.Set(reflect.ValueOf(json.RawMessage("1")))
			return
		}
		s := reflect.MakeSlice(v.Type(), 1, 1)
		fill(s.Index(0))
		v.Set(s)
	case reflect.Map:
		m := reflect.MakeMap(v.Type())
		k, e := reflect.New(v.Type().Key()).Elem(), reflect.New(v.Type().Elem()).Elem()
		fill(k)
		fill(e)
		m.SetMapIndex(k, e)
		v.Set(m)
	}
}

// unknownToKit is every member of the JSON value raw, read as the kit type typ,
// that the kit does not decode, as "Type.member".
func unknownToKit(t *testing.T, raw []byte, typ string, kit map[string]map[string]bool) []string {
	t.Helper()
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	var out []string
	var walk func(v any, typ string)
	walk = func(v any, typ string) {
		switch x := v.(type) {
		case []any:
			for _, e := range x {
				walk(e, typ)
			}
		case map[string]any:
			for k, e := range x {
				if !kit[typ][k] {
					out = append(out, typ+"."+k)
					continue
				}
				if child, ok := kitChild[typ][k]; ok {
					walk(e, child)
				}
			}
		}
	}
	walk(v, typ)
	sort.Strings(out)
	return out
}

// served is everything the version 1 contract can carry of a record, each read
// as the kit type that decodes it: the record as Served leaves it; a page holding
// it as Compact leaves it, and holding a record too large for a page, which
// Compact replaces by its reference; a detail read's envelope; and the record a
// plugin rebuilds from the detail read of that reference, chunk by chunk, from
// the bytes the store serves (json.Marshal(Served(r)), store/interaction_query.go).
func served(t *testing.T, r Record) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	put := func(name string, v any) {
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		out[name] = raw
	}
	put("InteractionRecord", Served(r))

	large := r
	large.Content = strings.Repeat("x", MaxReadBytes+1024) // more than a page holds, and more than one detail read
	var page Page
	fill(reflect.ValueOf(&page).Elem())
	page.Rows = []Record{Compact(r, "recorded", "inc"), Compact(large, "recorded", "inc")}
	if page.Rows[1].ContentRef == nil {
		t.Fatal("a record too large for a page was not compacted: the detail path is not exercised")
	}
	put("InteractionPage", page)

	whole, err := json.Marshal(Served(large))
	if err != nil {
		t.Fatal(err)
	}
	ref := page.Rows[1].ContentRef
	if ref.SHA256 != Hash(whole) {
		t.Fatal("the compacted row advertises other bytes than the detail read serves")
	}
	var rebuilt []byte
	reads := 0
	for offset := int64(0); ; reads++ {
		res, err := DetailRead(ReadRequest{Version: Version, Source: ref.Source, ID: ref.ID, Incarnation: ref.Incarnation, SHA256: ref.SHA256, Offset: offset, Length: MaxReadBytes}, whole)
		if err != nil {
			t.Fatal(err)
		}
		if reads == 0 {
			put("InteractionReadResult", res)
		}
		chunk, err := base64.StdEncoding.DecodeString(res.Data)
		if err != nil {
			t.Fatal(err)
		}
		rebuilt = append(rebuilt, chunk...)
		offset += int64(res.Bytes)
		if res.EOF {
			break
		}
	}
	if reads == 0 || string(rebuilt) != string(whole) {
		t.Fatalf("the detail reads did not rebuild the record (%d reads)", reads+1)
	}
	out["InteractionRecord (rebuilt from the detail read)"] = rebuilt
	return out
}

func fullRecord() Record {
	var r Record
	fill(reflect.ValueOf(&r).Elem())
	return r
}

// guard:tree
func TestEveryMemberServedToAPluginIsOneTheKitDecodes(t *testing.T) {
	rev, kit := kitMembers(t)
	pin, err := os.ReadFile("../../test/sdk-compat.rev")
	if err != nil {
		t.Fatal(err)
	}
	if want := strings.TrimSpace(string(pin)); rev != want {
		t.Fatalf("kit_v1_members.txt was copied from kit %s, and the host is held to kit %s (test/sdk-compat.rev): read the list again from that revision", rev, want)
	}
	for name, raw := range served(t, fullRecord()) {
		typ, _, _ := strings.Cut(name, " ")
		for _, m := range unknownToKit(t, raw, typ, kit) {
			t.Errorf("%s, in %s, is served to plugins and kit %.12s does not decode it: a kit-built plugin's read of any row holding it fails. Take it out in Served, or add it with the kit release that decodes it (testdata/kit_v1_members.txt)", m, name, rev)
		}
	}
}

// The guard's control is 66913c97's own shape: a record the store writes today,
// served without Served. The guard must name exactly what Served takes out.
func TestTheServedGuardRefusesTheShapeThatBrokeTheKit(t *testing.T) {
	_, kit := kitMembers(t)
	r := fullRecord()
	raw, err := json.Marshal(Page{Rows: []Record{r}})
	if err != nil {
		t.Fatal(err)
	}
	got := unknownToKit(t, raw, "InteractionPage", kit)
	want := []string{"InteractionDetails.exit_status", "InteractionProjectChange.by", "InteractionWorkChange.met", "InteractionWorkChange.promise", "InteractionWorkChange.resumes_on", "InteractionWorkChange.under"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("without Served the guard named %v; the members the kit refuses are %v", got, want)
	}
}

// A project change's By, read-only and kept to decode a development build's
// rows, is not served: version 1 decodes before and after only.
func TestAProjectChangesByIsNotServed(t *testing.T) {
	r := Record{ID: "p", Kind: Notice, Role: System, Details: Details{Project: &ProjectChange{After: ProjectContract{Outcome: "ship it"}, By: "a development build's hand"}}}
	got := Served(r).Details.Project
	if got.By != "" || got.After.Outcome != "ship it" {
		t.Fatalf("Served: %+v", got)
	}
	if r.Details.Project.By == "" {
		t.Fatal("Served changed the record it was given")
	}
}
