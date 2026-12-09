package app

import (
	"go/ast"
	"go/parser"
	"go/token"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"
)

func TestTheDoorAndAReloadAgreeOnWhatIsLive(t *testing.T) {
	atDoor := doorRestartVerdicts(t)
	wantSwitchKeys := map[string]bool{
		"agency.prefer_local_for_roles":           true,
		"certificate.direct_addresses":            true,
		"certificate.prepare":                     true,
		"certificate.prepare_certificate":         true,
		"certificate.relay_answer_seconds":        true,
		"certificate.relay_attach_burst":          true,
		"certificate.relay_attaches_per_second":   true,
		"certificate.relay_backoff_base_ms":       true,
		"certificate.relay_backoff_max_ms":        true,
		"certificate.relay_carried_max":           true,
		"certificate.relay_endpoint":              true,
		"certificate.relay_ping_seconds":          true,
		"certificate.route_mode":                  true,
		"contacts":                                true,
		"dashboard.access_code_seconds":           true,
		"dashboard.carried_idle_seconds":          true,
		"dashboard.channel_queue_bytes":           true,
		"dashboard.channel_sessions":              true,
		"dashboard.channel_stall_ms":              true,
		"dashboard.channels":                      true,
		"dashboard.direct_ready_allowance_ms":     true,
		"dashboard.direct_wait_ms":                true,
		"dashboard.expert":                        true,
		"dashboard.host":                          true,
		"dashboard.ice_servers":                   true,
		"dashboard.notices_off_dashboard":         true,
		"dashboard.page_ticket_seconds":           true,
		"dashboard.page_tickets":                  true,
		"dashboard.port":                          true,
		"dashboard.port_search_span":              true,
		"dashboard.record.first_view_bytes":       true,
		"dashboard.record.page_rows":              true,
		"dashboard.refusal_lines_per_minute":      true,
		"dashboard.refused_pauses":                true,
		"dashboard.sent_requests.kept":            true,
		"dashboard.sent_requests.max_bytes":       true,
		"dashboard.start_wait_seconds":            true,
		"dashboard.stranger_body_seconds":         true,
		"dashboard.tls":                           true,
		"dashboard.unsigned_request_burst":        true,
		"dashboard.unsigned_requests_per_second":  true,
		"genesis.bootstrap_url":                   true,
		"genesis.fetch_attempts":                  true,
		"genesis.fetch_timeout_ms":                true,
		"genesis.firewall_url":                    true,
		"genesis.ring5_retry_seconds":             true,
		"genesis.server_url":                      true,
		"identity.db_format":                      true,
		"identity.db_learn_dictionary":            true,
		"identity.db_optimize_levels":             true,
		"llm.failover":                            true,
		"llm.model":                               true,
		"llm.model_list_cache_seconds":            true,
		"llm.model_list_timeout_seconds":          true,
		"llm.probe_timeout_seconds":               true,
		"llm.provider":                            true,
		"llm.refused_retry_max_seconds":           true,
		"llm.retries":                             true,
		"llm.retry_backoff_ms":                    true,
		"llm.timeout_seconds":                     true,
		"logs.compress_days":                      true,
		"logs.dir":                                true,
		"logs.max_backups":                        true,
		"logs.max_bytes":                          true,
		"logs.max_days":                           true,
		"logs.max_total_bytes":                    true,
		"maintenance.backup_keep":                 true,
		"maintenance.enabled":                     true,
		"maintenance.on_demand_spacing_seconds":   true,
		"maintenance.restore_upload_idle_seconds": true,
		"memory.meaning_source":                   true,
		"overrides":                               true,
		"overrides_digest":                        true,
		"plugins.autoload":                        true,
		"plugins.catalog_refresh_minutes":         true,
		"plugins.catalog_url":                     true,
		"plugins.runtime.hardware_query_ms":       true,
		"plugins.runtime.max_compressed_bytes":    true,
		"plugins.runtime.max_depth":               true,
		"plugins.runtime.max_file_bytes":          true,
		"plugins.runtime.max_files":               true,
		"plugins.runtime.max_installed_bytes":     true,
		"plugins.runtime.roots_kept":              true,
		"prompt.max_tokens":                       true,
		"prompt.max_tool_result_chars":            true,
		"prompt.pulse_interval_seconds":           true,
		"prompt.recent_turns":                     true,
		"speech.heard_history.capacity":           true,
		"speech.heard_history.page_rows":          true,
		"speech.heard_history.retention_seconds":  true,
		"speech.heard_history.text_bytes":         true,
		"speech.mode":                             true,
		"speech.open_wait_seconds":                true,
		"speech.operator_speakers":                true,
		"speech.speakers":                         true,
		"speech.stt.language":                     true,
		"speech.stt.model":                        true,
		"speech.stt.monthly_minutes":              true,
		"speech.stt.provider":                     true,
		"speech.tts.model":                        true,
		"speech.tts.monthly_characters":           true,
		"speech.tts.provider":                     true,
		"speech.tts.voice":                        true,
		"timezone":                                true,
		"tools.shell_windows_utf8":                true,
		"updates.automatic":                       true,
		"witness.ask_again_seconds":               true,
		"witness.interval_events":                 true,
		"witness.platform_pubkey_path":            true,
		"witness.request_bytes_max":               true,
		"witness.tls_spki_sha256":                 true,
		"witness.url":                             true,
	}
	for k := range wantSwitchKeys {
		if _, ok := atDoor[k]; !ok {
			t.Errorf("door switch manifest missing key %q", k)
		}
	}
	for k := range atDoor {
		if !wantSwitchKeys[k] {
			t.Errorf("door switch carries unexpected key %q not in 112-key manifest", k)
		}
	}
	if len(atDoor) != len(wantSwitchKeys) {
		t.Fatalf("read %d keys from the door's switches, want exact %d-key set", len(atDoor), len(wantSwitchKeys))
	}

	for _, liveKey := range []string{"dashboard.expert", "dashboard.notices_off_dashboard", "memory.meaning_source"} {
		if restart, ok := atDoor[liveKey]; !ok || restart {
			t.Errorf("%s: door must apply it live (listed %v, restart %v)", liveKey, ok, restart)
		}
		if onReload, ok := reloadRestartVerdict(liveKey); !ok || onReload {
			t.Errorf("%s: reload must apply it live (found %v, restart %v)", liveKey, ok, onReload)
		}
	}

	atDoor["plugins.settings"] = false
	atDoor["plugins.grants"] = false

	delete(atDoor, "overrides_digest")

	if restart, ok := atDoor["witness.request_bytes_max"]; !ok || restart {
		t.Errorf("witness.request_bytes_max: the door does not apply it live (listed %v, restart %v)", ok, restart)
	}
	if _, ok := reloadRestartVerdict("witness.request_bytes_max"); ok {
		t.Error("witness.request_bytes_max answers to a configuration field: it is runtime state the store keeps, never config.json")
	}
	delete(atDoor, "witness.request_bytes_max")
	keys := make([]string, 0, len(atDoor))
	for k := range atDoor {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, key := range keys {
		onReload, ok := reloadRestartVerdict(key)
		if !ok {
			t.Errorf("%s: no configuration field answers to this key", key)
			continue
		}
		if atDoor[key] != onReload {
			t.Errorf("%s: the door says %s, a reload says %s", key, liveVerdict(atDoor[key]), liveVerdict(onReload))
		}
	}
}

func liveVerdict(restart bool) string {
	if restart {
		return "restart-required"
	}
	return "live"
}

func doorRestartVerdicts(t *testing.T) map[string]bool {
	t.Helper()
	fset := token.NewFileSet()
	consts := map[string]string{}
	mf, err := parser.ParseFile(fset, "meaning_source.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range mf.Decls {
		gd, ok := d.(*ast.GenDecl)
		if !ok || gd.Tok != token.CONST {
			continue
		}
		for _, sp := range gd.Specs {
			vs, ok := sp.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for i, name := range vs.Names {
				if i < len(vs.Values) {
					if lit, ok := vs.Values[i].(*ast.BasicLit); ok && lit.Kind == token.STRING {
						if val, uerr := strconv.Unquote(lit.Value); uerr == nil {
							consts[name.Name] = val
						}
					}
				}
			}
		}
	}
	verdicts := map[string]bool{}
	for _, file := range []string{"setup.go", "setup_sections.go"} {
		f, err := parser.ParseFile(fset, file, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			if !isDoorSwitchFunc(fn) {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				sw, ok := n.(*ast.SwitchStmt)
				if !ok {
					return true
				}
				if tag, ok := sw.Tag.(*ast.Ident); !ok || tag.Name != "key" {
					return true
				}
				for _, s := range sw.Body.List {
					clause := s.(*ast.CaseClause)
					restart := false
					ast.Inspect(clause, func(n ast.Node) bool {
						as, ok := n.(*ast.AssignStmt)
						if !ok || len(as.Lhs) != 1 {
							return true
						}
						switch lhs := as.Lhs[0].(type) {
						case *ast.Ident:
							if lhs.Name == "restart" {
								restart = true
							}
						case *ast.SelectorExpr:
							if lhs.Sel.Name == "restart" {
								restart = true
							}
						}
						return true
					})
					for _, e := range clause.List {
						var k string
						switch expr := e.(type) {
						case *ast.BasicLit:
							if expr.Kind != token.STRING {
								continue
							}
							k, _ = strconv.Unquote(expr.Value)
						case *ast.Ident:
							val, found := consts[expr.Name]
							if !found {
								t.Fatalf("unresolved switch key identifier %q in %s:%s", expr.Name, file, fn.Name.Name)
							}
							k = val
						default:
							continue
						}
						if _, dup := verdicts[k]; dup {
							t.Errorf("duplicate door switch key %q in %s:%s", k, file, fn.Name.Name)
						}
						verdicts[k] = verdicts[k] || restart
					}
				}
				return false
			})
		}
	}
	return verdicts
}

func isDoorSwitchFunc(fn *ast.FuncDecl) bool {
	if fn.Name.Name == "applyConfigChangeWith" {
		return true
	}
	if !strings.HasPrefix(fn.Name.Name, "change") || fn.Recv == nil || len(fn.Recv.List) != 1 {
		return false
	}
	star, ok := fn.Recv.List[0].Type.(*ast.StarExpr)
	if !ok {
		return false
	}
	id, ok := star.X.(*ast.Ident)
	return ok && id.Name == "configChange"
}

func reloadRestartVerdict(key string) (restart, ok bool) {
	base, edited := defaultConfig(), defaultConfig()
	field, ok := fieldForKey(reflect.ValueOf(edited).Elem(), strings.Split(key, "."))
	if !ok {
		return false, false
	}
	perturb(field)
	a, b := *base, *edited
	blankLiveAppliable(&a)
	blankLiveAppliable(&b)
	return !reflect.DeepEqual(a, b), true
}

func fieldForKey(v reflect.Value, path []string) (reflect.Value, bool) {
	for i, name := range path {
		if i == 0 && name == "witness" {
			name = "witness_server"
		}
		for v.Kind() == reflect.Pointer {
			if v.IsNil() {
				v.Set(reflect.New(v.Type().Elem()))
			}
			v = v.Elem()
		}
		if v.Kind() != reflect.Struct {
			return reflect.Value{}, false
		}
		next, found := reflect.Value{}, false
		for j := 0; j < v.NumField(); j++ {
			if strings.Split(v.Type().Field(j).Tag.Get("json"), ",")[0] == name {
				next, found = v.Field(j), true
				break
			}
		}
		if !found {
			return reflect.Value{}, false
		}
		v = next
	}
	return v, v.CanSet()
}

func perturb(v reflect.Value) {
	switch v.Kind() {
	case reflect.Bool:
		v.SetBool(!v.Bool())
	case reflect.String:
		v.SetString(v.String() + "-edited")
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		v.SetInt(v.Int() + 7)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		v.SetUint(v.Uint() + 7)
	case reflect.Float32, reflect.Float64:
		v.SetFloat(v.Float() + 0.5)
	case reflect.Pointer:
		if v.IsNil() {
			v.Set(reflect.New(v.Type().Elem()))
		}
		perturb(v.Elem())
	case reflect.Slice:
		v.Set(reflect.Append(v, reflect.New(v.Type().Elem()).Elem()))
	case reflect.Map:
		if v.IsNil() {
			v.Set(reflect.MakeMap(v.Type()))
		}
		k := reflect.New(v.Type().Key()).Elem()
		if k.Kind() == reflect.String {
			k.SetString("edited")
		}
		v.SetMapIndex(k, reflect.New(v.Type().Elem()).Elem())
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			if v.Type().Field(i).IsExported() {
				perturb(v.Field(i))
				return
			}
		}
	}
}
