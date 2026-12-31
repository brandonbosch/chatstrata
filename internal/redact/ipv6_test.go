package redact

import "testing"

func TestIPv6LeavesCodeIntact(t *testing.T) {
	e := piiEngine(t, DefaultPolicy())
	for _, text := range []string{
		"created_at::date",
		"select x::dec from t",
		"select x::bea",
		"(a)::decimal(10,2)",
		"payload->>'x'::float",
		"where ts::date)",
		"'2026-01-01'::date",
		"std::face",
		"ab::cdx",
		"Foo::Bar",
		"std::ad::Thing",
		"crate::de::Deserialize",
		"a::before { }",
		"a::-webkit-scrollbar",
		`{"sql":"select created_at::date"}`,
	} {
		result, err := e.Redact(text)
		if err != nil {
			t.Fatal(err)
		}
		if result.Text != text || len(result.Findings) != 0 {
			t.Errorf("%q changed: %q", text, result.Text)
		}
	}
}

func TestIPv6StillRedacted(t *testing.T) {
	e := piiEngine(t, DefaultPolicy())
	const ip = "[REDACTED:IP]"
	for _, tc := range []struct{ text, want string }{
		{"::ffff:10.0.0.1", ip},
		{"2001:db8::1", ip},
		{"fe80::1%en0", ip},
		{"[2001:db8::1]:443", "[" + ip + "]:443"},
		{"2001:db8::1 is up", ip + " is up"},
		{"ping 2001:db8::1", "ping " + ip},
		{"at 2001:db8::1.", "at " + ip + "."},
		{"at 2001:db8::1: down", "at " + ip + ": down"},
		{"fe80::1, fe80::2;", ip + ", " + ip + ";"},
		{"fe80::1:port", ip + ":port"},
		{"2001:db8::1/64", ip + "/64"},
		{"2001:db8::/32", ip + "/32"},
		{"fe80::/10", ip + "/10"},
		{"net 2001:db8:: ok", "net " + ip + " ok"},
		{`'fe80::1' "fe80::1"`, `'` + ip + `' "` + ip + `"`},
		{`{"ip":"fe80::1"}`, `{"ip":"` + ip + `"}`},
		{`"up\nfe80::1\tfe80::2"`, `"up\n` + ip + `\t` + ip + `"`},
		{"ip=2001:db8::1", "ip=" + ip},
		{"ip:2001:db8::1", "ip:" + ip},
		{"addr2001:db8::1", "addr" + ip},
		{"2001:db8::1xyz", ip + "xyz"},
		{"地址fe80::1是", "地址" + ip + "是"},
		// A whole valid address standing alone is ambiguous: redact it.
		{"value ::da end", "value " + ip + " end"},
		{"ab::cd", ip},
	} {
		result, err := e.Redact(tc.text)
		if err != nil {
			t.Fatal(err)
		}
		if result.Text != tc.want {
			t.Errorf("%q -> %q, want %q", tc.text, result.Text, tc.want)
		}
	}
}
