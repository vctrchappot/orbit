package api

// The Service API against contracts/service-api. Other systems are built on that
// file, so it has to say exactly what the server does, and it must not break.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/vctr/compute-hub/services/core/internal/model"
	"gopkg.in/yaml.v3"
)

type object = map[string]any

func loadContract(t *testing.T, name string) object {
	t.Helper()
	raw, err := os.ReadFile("../../../../contracts/service-api/" + name)
	if err != nil {
		t.Skip("contracts are not part of this checkout")
	}
	var doc any
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	// The validator only knows the types of JSON.
	raw, err = json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	out, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	return out.(object)
}

// at follows keys and references. It is nil when there is nothing.
func at(doc object, from any, keys ...string) any {
	for i := 0; ; i++ {
		m, _ := from.(object)
		if ref, ok := m["$ref"].(string); ok {
			from = at(doc, doc, strings.Split(strings.TrimPrefix(ref, "#/"), "/")...)
			m, _ = from.(object)
		}
		if i == len(keys) {
			return from
		}
		if m == nil {
			return nil
		}
		from = m[keys[i]]
	}
}

type operation struct {
	method, path string
	doc          object
}

func operations(doc object) (out []operation) {
	for path, item := range doc["paths"].(object) {
		for method, op := range item.(object) {
			if method != "parameters" {
				out = append(out, operation{strings.ToUpper(method), path, op.(object)})
			}
		}
	}
	return out
}

func texts(v any) (out []string) {
	list, _ := v.([]any)
	for _, e := range list {
		out = append(out, fmt.Sprint(e))
	}
	return out
}

func sameSet(t *testing.T, what string, contract, code []string) {
	t.Helper()
	slices.Sort(contract)
	slices.Sort(code)
	if !slices.Equal(contract, code) {
		t.Errorf("%s: the contract has\n%v, the code\n%v", what, contract, code)
	}
}

func TestServiceContractMatchesTheCode(t *testing.T) {
	doc := loadContract(t, "v1.yaml")
	enum := func(name string) []string { return texts(at(doc, doc, "components", "schemas", name, "enum")) }

	contract, code := []string{}, []string{}
	for _, op := range operations(doc) {
		scope, said := op.doc["x-orbit-scope"]
		if !said {
			t.Errorf("%s %s does not say which scope it needs", op.method, op.path)
		}
		if scope == nil {
			scope = ""
		}
		contract = append(contract, fmt.Sprintf("%s %s [%s]", op.method, op.path, scope))
	}
	for _, rt := range new(Server).serviceRoutes() {
		code = append(code, fmt.Sprintf("%s %s [%s]", rt.method, rt.path, rt.scope))
	}
	sameSet(t, "endpoints", contract, code)
	sameSet(t, "scopes", enum("Scope"), slices.Clone(model.ServiceScopes))
	sameSet(t, "events", texts(at(doc, doc, "components", "schemas", "Event", "properties", "type", "enum")), slices.Collect(maps.Values(serviceEvents)))
	sameSet(t, "error codes", enum("ErrorCode"), slices.Collect(maps.Keys(serviceErrors)))
	if v := at(doc, doc, "info", "version"); v != ServiceAPIVersion {
		t.Errorf("the contract has the version %v, the code %s", v, ServiceAPIVersion)
	}

	// The table of statuses in the description of errors.
	table := at(doc, doc, "components", "responses", "Error", "description").(string)
	row := regexp.MustCompile(`(?m)^\| (\d+) \| (.+) \|$`)
	codes := regexp.MustCompile("`([a-z_]+)`")
	statuses := map[string]int{}
	for _, m := range row.FindAllStringSubmatch(table, -1) {
		for _, c := range codes.FindAllStringSubmatch(m[2], -1) {
			var n int
			_, _ = fmt.Sscan(m[1], &n)
			statuses[c[1]] = n
		}
	}
	if !maps.Equal(statuses, serviceErrors) {
		t.Errorf("statuses: the contract has\n%v, the code\n%v", statuses, serviceErrors)
	}
	for from, to := range serviceCodes {
		if serviceErrors[to] == 0 {
			t.Errorf("%s becomes %s, which the contract does not know", from, to)
		}
		if serviceErrors[from] != 0 {
			t.Errorf("%s is in the contract and translated all the same", from)
		}
	}
}

// ---------- breaking changes ----------

// breaking lists what would hurt a client that was written for old. request says
// which side of the talk the schema is on: who sends may get more freedom, who
// reads may get more to read.
type breaking struct {
	old, now object
	seen     map[string]bool
	found    []string
}

func (b *breaking) say(where, format string, args ...any) {
	b.found = append(b.found, where+": "+fmt.Sprintf(format, args...))
}

func (b *breaking) schema(where string, old, now any, request bool) {
	if ref, ok := old.(object); ok {
		if name, ok := ref["$ref"].(string); ok {
			key := fmt.Sprint(name, request)
			if b.seen[key] {
				return
			}
			b.seen[key], where = true, name[strings.LastIndex(name, "/")+1:]
		}
	}
	o, _ := at(b.old, old).(object)
	n, _ := at(b.now, now).(object)
	if o == nil {
		return
	}
	if n == nil {
		b.say(where, "is gone")
		return
	}
	types := func(s object) []string {
		if one, ok := s["type"].(string); ok {
			return []string{one}
		}
		return texts(s["type"])
	}
	within := func(a, b []string) bool {
		return !slices.ContainsFunc(a, func(v string) bool {
			return !slices.Contains(b, v) && !(v == "integer" && slices.Contains(b, "number"))
		})
	}
	ot, nt := types(o), types(n)
	if request && len(nt) > 0 && !within(ot, nt) || !request && !within(nt, ot) {
		b.say(where, "the type was %v and is %v", ot, nt)
	}
	oe, ne := texts(o["enum"]), texts(n["enum"])
	if request && len(ne) > 0 && (len(oe) == 0 || !within(oe, ne)) {
		b.say(where, "no longer accepts all of %v", oe)
	}
	if !request && len(oe) > 0 && (len(ne) == 0 || !within(ne, oe)) && o["x-extensible-enum"] != true {
		b.say(where, "new values in a list that is not extensible: %v", ne)
	}
	if o["x-extensible-enum"] == true && n["x-extensible-enum"] != true {
		b.say(where, "the list is not extensible any more")
	}
	if fmt.Sprint(o["const"]) != fmt.Sprint(n["const"]) || fmt.Sprint(o["format"]) != fmt.Sprint(n["format"]) {
		b.say(where, "another constant or format")
	}
	if request {
		if fmt.Sprint(o["pattern"]) != fmt.Sprint(n["pattern"]) && n["pattern"] != nil {
			b.say(where, "another pattern; check by hand that it accepts everything that the old one did")
		}
		for key, tighter := range map[string]func(o, n float64) bool{
			"minimum": func(o, n float64) bool { return n > o }, "minLength": func(o, n float64) bool { return n > o }, "minItems": func(o, n float64) bool { return n > o },
			"maximum": func(o, n float64) bool { return n < o }, "maxLength": func(o, n float64) bool { return n < o }, "maxItems": func(o, n float64) bool { return n < o },
			"maxProperties": func(o, n float64) bool { return n < o },
		} {
			if n[key] == nil {
				continue
			}
			var was, is float64
			_, _ = fmt.Sscan(fmt.Sprint(n[key]), &is)
			if o[key] == nil {
				b.say(where, "new limit %s", key)
			} else if _, _ = fmt.Sscan(fmt.Sprint(o[key]), &was); tighter(was, is) {
				b.say(where, "%s is stricter", key)
			}
		}
		if fmt.Sprint(o["default"]) != fmt.Sprint(n["default"]) {
			b.say(where, "another default")
		}
	}
	or, nr := texts(o["required"]), texts(n["required"])
	if request && !within(nr, or) {
		b.say(where, "more is required: %v", nr)
	}
	if !request && !within(or, nr) {
		b.say(where, "less is promised: %v", nr)
	}
	op, _ := o["properties"].(object)
	np, _ := n["properties"].(object)
	for name, was := range op {
		if np[name] == nil {
			b.say(where+"."+name, "is gone")
		} else {
			b.schema(where+"."+name, was, np[name], request)
		}
	}
	if o["items"] != nil {
		b.schema(where+"[]", o["items"], n["items"], request)
	}
	if more, ok := o["additionalProperties"].(object); ok {
		b.schema(where+"{}", more, n["additionalProperties"], request)
	}
}

func breakingChanges(old, now object) []string {
	b := &breaking{old: old, now: now, seen: map[string]bool{}}
	const media = "application/json"
	for _, op := range operations(old) {
		where := op.method + " " + op.path
		method := strings.ToLower(op.method)
		n, _ := at(now, now, "paths", op.path, method).(object)
		if n == nil {
			b.say(where, "is gone")
			continue
		}
		if op.doc["x-orbit-scope"] != n["x-orbit-scope"] || op.doc["operationId"] != n["operationId"] {
			b.say(where, "another scope or operationId")
		}
		params := func(doc object, item any) map[string]object {
			out := map[string]object{}
			for _, list := range []any{at(doc, item, "parameters"), at(doc, item, method, "parameters")} {
				l, _ := list.([]any)
				for _, p := range l {
					p := at(doc, p).(object)
					out[fmt.Sprint(p["in"], " ", p["name"])] = p
				}
			}
			return out
		}
		op1, np := params(old, at(old, old, "paths", op.path)), params(now, at(now, now, "paths", op.path))
		for name, p := range np {
			if was := op1[name]; p["required"] == true && (was == nil || was["required"] != true) {
				b.say(where, "the parameter %s is required now", name)
			}
		}
		for name, p := range op1 {
			if np[name] == nil {
				b.say(where, "the parameter %s is gone", name)
			} else {
				b.schema(where+" "+name, p["schema"], np[name]["schema"], true)
			}
		}
		was, is := at(old, op.doc, "requestBody", "content", media, "schema"), at(now, n, "requestBody", "content", media, "schema")
		if was == nil && is != nil && at(now, n, "requestBody", "required") == true {
			b.say(where, "needs a body now")
		}
		b.schema(where+" body", was, is, true)
		statuses := op.doc["responses"].(object)
		for status, res := range statuses {
			if at(now, n, "responses", status) == nil {
				b.say(where, "the answer %s is gone", status)
				continue
			}
			b.schema(where+" "+status, at(old, res, "content", media, "schema"), at(now, n, "responses", status, "content", media, "schema"), false)
		}
		for status := range n["responses"].(object) {
			if statuses[status] == nil {
				b.say(where, "the new answer %s; clients know the others only", status)
			}
		}
	}
	slices.Sort(b.found)
	return b.found
}

func TestServiceContractBreaksNobody(t *testing.T) {
	old, now := loadContract(t, "v1.lock.yaml"), loadContract(t, "v1.yaml")
	for _, what := range breakingChanges(old, now) {
		t.Error(what)
	}
	if v := fmt.Sprint(at(now, now, "info", "version")); !strings.HasPrefix(v, "1.") {
		t.Errorf("version %s is served under /v1", v)
	}
	raw := func(doc object) string { b, _ := json.Marshal(doc); return string(b) }
	if raw(old) != raw(now) && at(old, old, "info", "version") == at(now, now, "info", "version") {
		t.Error("the contract changed, but its version did not. Raise info.version; with the release, copy v1.yaml to v1.lock.yaml.")
	}
}

// A check that never finds anything would look the same.
func TestBreakingChangesAreFound(t *testing.T) {
	schemas := func(doc object, name string) object { return at(doc, doc, "components", "schemas", name).(object) }
	props := func(doc object, name string) object { return schemas(doc, name)["properties"].(object) }
	for what, change := range map[string]func(object){
		"DELETE /credential: is gone": func(d object) { delete(d["paths"].(object), "/credential") },
		"Workload.state: is gone":     func(d object) { delete(props(d, "Workload"), "state") },
		"Workload: less is promised":  func(d object) { schemas(d, "Workload")["required"] = []any{"id"} },
		"POST /workloads body: more is required": func(d object) {
			schemas(d, "Deployment")["required"] = []any{"reference", "name", "blueprint_id", "secrets"}
		},
		"Node.cpus: the type was":          func(d object) { props(d, "Node")["cpus"].(object)["type"] = "string" },
		"Name: maxLength is stricter":      func(d object) { schemas(d, "Name")["maxLength"] = 10 },
		"Protocol: new values in a list":   func(d object) { schemas(d, "Protocol")["enum"] = []any{"tcp", "udp", "sctp"} },
		"Protocol: no longer accepts":      func(d object) { schemas(d, "Protocol")["enum"] = []any{"tcp"} },
		"GET /nodes: another scope":        func(d object) { at(d, d, "paths", "/nodes", "get").(object)["x-orbit-scope"] = "events:read" },
		"GET /workloads: the parameter":    func(d object) { at(d, d, "paths", "/workloads", "get").(object)["parameters"] = []any{} },
		"POST /placements: the new answer": func(d object) { at(d, d, "paths", "/placements", "post", "responses").(object)["202"] = object{} },
	} {
		now := loadContract(t, "v1.yaml")
		change(now)
		if found := breakingChanges(loadContract(t, "v1.yaml"), now); !slices.ContainsFunc(found, func(s string) bool { return strings.HasPrefix(s, what) }) {
			t.Errorf("%q was not found in %q", what, found)
		}
	}
	more := loadContract(t, "v1.yaml")
	props(more, "Workload")["zone"], props(more, "Deployment")["zone"] = object{"type": "string"}, object{"type": "string"}
	schemas(more, "WorkloadState")["enum"] = append(schemas(more, "WorkloadState")["enum"].([]any), "sleeping")
	more["paths"].(object)["/zones"] = object{"get": object{"responses": object{}}}
	if found := breakingChanges(loadContract(t, "v1.yaml"), more); len(found) > 0 {
		t.Errorf("additions are allowed: %q", found)
	}
}

// ---------- requests and answers ----------

// contractChecker holds what is sent and answered against the schemas. Here a field
// that the contract does not know is a mistake, although clients have to ignore it.
type contractChecker struct {
	doc      object
	compiler *jsonschema.Compiler
	patterns map[string]*regexp.Regexp
	used     map[string]bool // operations that worked
}

func newContractChecker(t *testing.T) *contractChecker {
	doc := loadContract(t, "v1.yaml")
	var strict func(any)
	strict = func(v any) {
		switch v := v.(type) {
		case object:
			if _, is := v["properties"].(object); is && v["type"] == "object" && v["additionalProperties"] == nil {
				v["additionalProperties"] = false
			}
			for _, e := range v {
				strict(e)
			}
		case []any:
			for _, e := range v {
				strict(e)
			}
		}
	}
	strict(doc)
	c := &contractChecker{doc: doc, compiler: jsonschema.NewCompiler(), patterns: map[string]*regexp.Regexp{}, used: map[string]bool{}}
	c.compiler.AssertFormat()
	if err := c.compiler.AddResource("contract.json", doc); err != nil {
		t.Fatal(err)
	}
	for path := range doc["paths"].(object) {
		c.patterns[path] = regexp.MustCompile("^" + regexp.MustCompile(`\\\{[a-z]+\\\}`).ReplaceAllString(regexp.QuoteMeta(path), "[^/]+") + "$")
	}
	return c
}

func (c *contractChecker) valid(t *testing.T, what, pointer string, raw []byte) {
	t.Helper()
	schema, err := c.compiler.Compile("contract.json#" + pointer)
	if err != nil {
		t.Fatal(err)
	}
	v, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err == nil {
		err = schema.Validate(v)
	}
	if err != nil {
		t.Errorf("%s is not as the contract says: %v\n%s", what, err, raw)
	}
}

// check looks at one request that was answered.
func (c *contractChecker) check(t *testing.T, method, path string, request []byte, res *http.Response, body []byte) {
	t.Helper()
	path, _, _ = strings.Cut(path, "?")
	what := method + " " + path
	if res.Header.Get("Orbit-Request-Id") == "" || res.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("%s: headers are missing: %v", what, res.Header)
	}
	if res.StatusCode >= 400 {
		c.valid(t, what, "/components/schemas/Error", body)
		var e struct {
			Error struct {
				Code      string
				RequestID string `json:"request_id"`
			}
		}
		_ = json.Unmarshal(body, &e)
		if serviceErrors[e.Error.Code] != res.StatusCode || e.Error.RequestID != res.Header.Get("Orbit-Request-Id") {
			t.Errorf("%s: status %d with %s", what, res.StatusCode, body)
		}
		return
	}
	template := ""
	for p, re := range c.patterns {
		if re.MatchString(path) && (template == "" || !strings.Contains(p, "{")) {
			template = p
		}
	}
	op, _ := at(c.doc, c.doc, "paths", template, strings.ToLower(method)).(object)
	if op == nil {
		t.Fatalf("%s is not in the contract", what)
	}
	c.used[method+" "+template] = true
	pointer := "/paths/" + strings.NewReplacer("~", "~0", "/", "~1").Replace(template) + "/" + strings.ToLower(method)
	if at(c.doc, op, "requestBody", "content", "application/json", "schema") != nil {
		if ref := op["requestBody"].(object)["$ref"]; ref != nil {
			c.valid(t, "the request "+what, strings.TrimPrefix(ref.(string), "#")+"/content/application~1json/schema", request)
		} else {
			c.valid(t, "the request "+what, pointer+"/requestBody/content/application~1json/schema", request)
		}
	}
	answer := at(c.doc, op, "responses", fmt.Sprint(res.StatusCode))
	if answer == nil {
		t.Errorf("%s: the contract has no answer %d", what, res.StatusCode)
	} else if at(c.doc, answer, "content") != nil {
		c.valid(t, "the answer to "+what, pointer+"/responses/"+fmt.Sprint(res.StatusCode)+"/content/application~1json/schema", body)
	} else if len(bytes.TrimSpace(body)) > 0 {
		t.Errorf("%s: the contract says nothing about this body: %s", what, body)
	}
}

func TestExamplesOfTheContract(t *testing.T) {
	c := newContractChecker(t)
	example := func(path string) []byte {
		b, _ := json.Marshal(at(c.doc, c.doc, "paths", path, "post", "requestBody", "content", "application/json", "example"))
		return b
	}
	c.valid(t, "the example of a deployment", "/components/schemas/Deployment", example("/workloads"))
	c.valid(t, "the example of a blueprint", "/components/schemas/BlueprintSpec", example("/blueprints"))
	var spec blueprintSpec
	if err := json.Unmarshal(example("/blueprints"), &spec); err != nil {
		t.Fatal(err)
	}
	spec.normalize()
	if err := spec.check(); err != nil {
		t.Error("the server refuses the example of a blueprint:", err)
	}
	if _, err := spec.build(map[string]string{"title": "Gardening"}, nil); err != nil {
		t.Error(err)
	}
}
