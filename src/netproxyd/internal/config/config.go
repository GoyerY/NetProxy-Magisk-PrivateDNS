package config

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/processlock"
)

type HostConfig struct {
	AutoStart                bool                           `json:"auto_start"`
	TrafficStatistics        bool                           `json:"traffic_statistics"`
	LastTailscaleControlURL  string                         `json:"last_tailscale_control_url,omitempty"`
	API                      APIConfig                      `json:"api"`
	SubscriptionPolicyGroups SubscriptionPolicyGroupsPolicy `json:"subscription_policy_groups"`
	WiFi                     WiFiPolicy                     `json:"wifi"`
}

type SubscriptionPolicyGroupsPolicy struct {
	Enabled     bool `json:"enabled"`
	IncludeAuto bool `json:"include_auto"`
}

func (policy SubscriptionPolicyGroupsPolicy) Equal(other SubscriptionPolicyGroupsPolicy) bool {
	return policy.Enabled == other.Enabled && policy.IncludeAuto == other.IncludeAuto
}

type APIConfig struct {
	Listen       string   `json:"listen"`
	Secret       string   `json:"secret"`
	AllowOrigins []string `json:"allow_origins"`
}

const (
	DefaultAPIListen = "127.0.0.1:9090"
	DefaultAPISecret = "NETPROXY"
)

var apiSecretPattern = regexp.MustCompile(`^[A-Za-z0-9._~+/-]{8,256}$`)

func (config APIConfig) Validate() error {
	address, err := netip.ParseAddrPort(config.Listen)
	if err != nil || !slices.Contains([]string{"127.0.0.1", "::1", "0.0.0.0"}, address.Addr().String()) || address.String() != config.Listen || address.Port() == 0 {
		return errors.New("API 监听地址必须为带有效端口的回环地址或 0.0.0.0")
	}
	if config.Secret != "" && !apiSecretPattern.MatchString(config.Secret) {
		return errors.New("API secret 必须为空或为 8–256 位字母、数字或 ._~+/-")
	}
	for _, origin := range config.AllowOrigins {
		if origin == "*" {
			continue
		}
		u, err := url.Parse(origin)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || strings.Count(origin, "*") > 1 || origin != u.Scheme+"://"+u.Host {
			return errors.New("allow_origins 必须为 * 或至多含一个通配符的 HTTP(S) 来源")
		}
	}
	return nil
}

func (config APIConfig) AllowedOrigin(origin string) string {
	if len(config.AllowOrigins) == 0 || slices.Contains(config.AllowOrigins, "*") {
		return "*"
	}
	for _, pattern := range config.AllowOrigins {
		prefix, suffix, wild := strings.Cut(pattern, "*")
		if !wild && origin == pattern || wild && len(origin) >= len(prefix)+len(suffix) && strings.HasPrefix(origin, prefix) && strings.HasSuffix(origin, suffix) {
			return origin
		}
	}
	return ""
}

func (config APIConfig) Equal(other APIConfig) bool {
	return config.Listen == other.Listen && config.Secret == other.Secret && slices.Equal(config.AllowOrigins, other.AllowOrigins)
}

func (config APIConfig) LocalURL() string {
	return "http://" + strings.Replace(config.Listen, "0.0.0.0:", "127.0.0.1:", 1)
}

type WiFiPolicy struct {
	Enabled        bool     `json:"enabled"`
	Mode           string   `json:"mode"`
	Blacklist      []string `json:"blacklist"`
	Whitelist      []string `json:"whitelist"`
	ProxyOnNonWiFi bool     `json:"proxy_on_non_wifi"`
}

func (policy WiFiPolicy) Equal(other WiFiPolicy) bool {
	return policy.Enabled == other.Enabled && policy.Mode == other.Mode &&
		policy.ProxyOnNonWiFi == other.ProxyOnNonWiFi &&
		slices.Equal(policy.Blacklist, other.Blacklist) && slices.Equal(policy.Whitelist, other.Whitelist)
}

// DefaultModule 返回全新配置使用的唯一默认值集合。
func DefaultModule() HostConfig {
	return HostConfig{
		TrafficStatistics:        true,
		API:                      APIConfig{Listen: DefaultAPIListen, Secret: DefaultAPISecret, AllowOrigins: []string{}},
		SubscriptionPolicyGroups: SubscriptionPolicyGroupsPolicy{Enabled: true, IncludeAuto: false},
		WiFi:                     WiFiPolicy{Mode: "blacklist", Blacklist: []string{}, Whitelist: []string{}, ProxyOnNonWiFi: true},
	}
}

func LoadModule(path string) (HostConfig, error) {
	content, err := read(path)
	if err != nil {
		return HostConfig{}, err
	}
	return ParseModule(content)
}

// LoadAPI keeps the management endpoint available when unrelated module settings need repair.
func LoadAPI(path string) (APIConfig, error) {
	content, err := read(path)
	if err != nil {
		return APIConfig{}, err
	}
	var fields map[string]jsontext.Value
	if err := json.Unmarshal(content, &fields); err != nil || fields == nil {
		return APIConfig{}, errors.New("模块 JSON 配置无效")
	}
	value, exists := fields["api"]
	if !exists {
		return DefaultModule().API, nil
	}
	if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
		return APIConfig{}, errors.New("模块配置字段不能为 null")
	}
	config := DefaultModule().API
	if err := json.Unmarshal(value, &config, json.RejectUnknownMembers(true)); err != nil {
		return APIConfig{}, errors.New("API 配置格式无效")
	}
	return config, config.Validate()
}

func read(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return nil, errors.New("模块配置必须为仅所有者可读写的普通文件")
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return content, nil
}

func ParseModule(content []byte) (HostConfig, error) {
	// JSON null 会把布尔、字符串和结构体静默置零；模块配置不允许这种隐式重置。
	decoder := jsontext.NewDecoder(bytes.NewReader(content))
	for {
		token, err := decoder.ReadToken()
		if err == io.EOF {
			break
		}
		if err != nil {
			return HostConfig{}, fmt.Errorf("模块 JSON 配置无效: %w", err)
		}
		if token.Kind() == 'n' {
			return HostConfig{}, errors.New("模块配置字段不能为 null")
		}
	}
	config := DefaultModule()
	if err := json.Unmarshal(content, &config, json.RejectUnknownMembers(true)); err != nil {
		return HostConfig{}, fmt.Errorf("模块 JSON 配置无效: %w", err)
	}
	return config, config.validate()
}

func (config HostConfig) validate() error {
	if !ValidTailscaleControlURL(config.LastTailscaleControlURL) {
		return errors.New("Tailscale 控制服务器应为 HTTPS 地址")
	}
	if err := config.API.Validate(); err != nil {
		return err
	}
	if config.WiFi.Mode != "blacklist" && config.WiFi.Mode != "whitelist" {
		return errors.New("wifi.mode 只能是 blacklist 或 whitelist")
	}
	for _, list := range []struct {
		field string
		ssids []string
	}{{"blacklist", config.WiFi.Blacklist}, {"whitelist", config.WiFi.Whitelist}} {
		seen := make(map[string]bool, len(list.ssids))
		for _, ssid := range list.ssids {
			if err := ValidateSSID(ssid); err != nil {
				return fmt.Errorf("wifi.%s: %w", list.field, err)
			}
			if seen[ssid] {
				return fmt.Errorf("wifi.%s 包含重复的 Wi-Fi 名称", list.field)
			}
			seen[ssid] = true
		}
	}
	return nil
}

var controlHostLabel = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)

// ValidTailscaleControlURL 判断受管控制服务器是否为 HTTPS 来源，空值使用官方服务。
func ValidTailscaleControlURL(value string) bool {
	if value == "" {
		return true
	}
	u, err := url.Parse(value)
	if err != nil || value != "https://"+u.Host || strings.HasSuffix(u.Host, ":") {
		return false
	}
	if u.Port() != "" {
		port, err := strconv.ParseUint(u.Port(), 10, 16)
		if err != nil || port == 0 || u.Port()[0] == '0' {
			return false
		}
	}
	if strings.HasPrefix(u.Host, "[") {
		ip, err := netip.ParseAddr(u.Hostname())
		return err == nil && ip.Is6() && ip.Zone() == ""
	}
	for label := range strings.SplitSeq(u.Hostname(), ".") {
		if !controlHostLabel.MatchString(label) {
			return false
		}
	}
	return len(u.Hostname()) <= 253
}

// OfficialTailscaleControl 兼容显式填写官方地址的原生端点。
func OfficialTailscaleControl(value string) bool {
	switch strings.ToLower(strings.TrimSuffix(value, ":443")) {
	case "", "https://controlplane.tailscale.com", "https://login.tailscale.com":
		return true
	}
	return false
}

func ValidateSSID(ssid string) error {
	if len(ssid) == 0 || len(ssid) > 32 || !utf8.ValidString(ssid) || strings.ContainsFunc(ssid, unicode.IsControl) {
		return errors.New("Wi-Fi 名称必须为 1 至 32 字节的 UTF-8 文本，不能包含控制字符")
	}
	return nil
}

// Editor 在显式持有文件锁期间完成配置读改写。
type Editor struct {
	*processlock.Lock
}

func Lock(ctx context.Context, path string) (*Editor, error) {
	lock, err := processlock.Acquire(ctx, path+".lock")
	if err != nil {
		return nil, err
	}
	return &Editor{Lock: lock}, nil
}
