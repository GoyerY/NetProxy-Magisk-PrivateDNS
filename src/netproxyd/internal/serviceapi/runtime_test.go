package serviceapi

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestServiceConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	load := func(entries string) (*Client, error) {
		t.Helper()
		if err := os.WriteFile(path, []byte(`{"services":[`+entries+`]}`), 0600); err != nil {
			t.Fatal(err)
		}
		return Load(path)
	}
	const api = `{"type":"api","listen":"127.0.0.1","listen_port":3456,"secret":"private-marker"}`
	for addr, want := range map[string]string{"127.0.0.2": "127.0.0.2:3456", "0.0.0.0": "127.0.0.1:3456", "::": "[::1]:3456", "::1": "[::1]:3456"} {
		e, err := load(`{"type":"other"},` + strings.Replace(api, "127.0.0.1", addr, 1))
		if err != nil || e.baseURL != "http://"+want || e.secret != "private-marker" {
			t.Fatalf("listen %s: %v", addr, err)
		}
	}
	for i, invalid := range []string{"", api + "," + api, strings.Replace(api, "127.0.0.1", "192.0.2.1", 1), strings.Replace(api, "3456", "0", 1), strings.Replace(api, "3456", "65536", 1), strings.Replace(api, "private-marker", "", 1), strings.Replace(api, "{", `{"tls":{"enabled":true},`, 1)} {
		if _, err := load(invalid); err == nil || strings.Contains(err.Error(), "private-marker") {
			t.Fatalf("invalid case %d accepted or leaked credentials", i)
		}
	}
}

func TestRuntimeReusesClientUntilActivation(t *testing.T) {
	first, err := New("127.0.0.1:1234", "first")
	if err != nil {
		t.Fatal(err)
	}
	second, err := New("127.0.0.1:1234", "second")
	if err != nil {
		t.Fatal(err)
	}
	r := &Runtime{}
	for _, want := range []*Client{first, second} {
		r.Activate(want)
		for range 2 {
			if got, err := r.Client(); err != nil || got != want {
				t.Fatal("同一运行实例应复用客户端", err)
			}
		}
	}
	r.Activate(nil)
	if _, err := r.Client(); err == nil {
		t.Fatal("停用后不应继续使用旧客户端")
	}
}

func TestTailscaleControlOrigin(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	const doc = `{"services":[{"type":"api","listen":"127.0.0.1","listen_port":3456,"secret":"fixture"}],
		"endpoints":[{"type":"tailscale","tag":"netproxy-tailscale","control_url":"https://hs.example.org:8443"},
			{"type":"tailscale","tag":"other","control_url":"https://other.example.org"}]}`
	if err := os.WriteFile(path, []byte(doc), 0600); err != nil {
		t.Fatal(err)
	}
	client, err := (&Runtime{Config: path}).Client()
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	control := client.tailscaleControl
	if !validTailscaleLoginURL(control, "https://hs.example.org:8443/register/example?ok=1") ||
		!validTailscaleLoginURL("", "https://login.tailscale.com/a/example") ||
		!validTailscaleLoginURL("https://hs.example.org:443", "https://hs.example.org/register/example") {
		t.Fatal("应接受当前控制服务器的同源登录链接")
	}
	for _, link := range []string{
		"https://login.tailscale.com/a/example", "https://other.example.org/register/example",
		"https://hs.example.org/register/example", "https://hs.example.org.invalid:8443/register/example",
		"https://user@hs.example.org:8443/register/example", "http://hs.example.org:8443/register/example",
		"https://hs.example.org:8443@other.example.org/register/example", "javascript:alert(1)",
	} {
		if validTailscaleLoginURL(control, link) {
			t.Errorf("不应允许 %q", link)
		}
	}
}
