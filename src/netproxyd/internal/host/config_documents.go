package host

import (
	"bytes"
	"crypto/sha256"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/paths"
	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/platform"
)

// ConfigDocument 是配置工作台可见的文件摘要。
type ConfigDocument struct {
	ID       string `json:"id"`
	Filename string `json:"filename"`
	Category string `json:"category"`
	Editable bool   `json:"editable"`
	Section  string `json:"section,omitempty"`
}

var configSections = []string{
	"log", "dns", "ntp", "certificate", "certificate_providers",
	"http_clients", "network_namespaces", "endpoints", "inbounds", "outbounds",
	"providers", "route", "services", "experimental",
}

func configSection(target string) string {
	if section, found := strings.CutPrefix(target, "netproxy/"); found && (section == "api" || section == "wifi" || section == "auto_start" || section == "traffic_statistics" || section == "last_tailscale_control_url" || section == "subscription_policy_groups") {
		return section
	}
	if section, found := strings.CutPrefix(target, "inbound/"); found && (section == "backend" || section == "root_policy" || section == "app" || section == "ebpf" || section == "tun") {
		return section
	}
	section, hasPrefix := strings.CutPrefix(target, "singbox/")
	if hasPrefix && slices.Contains(configSections, section) {
		return section
	}
	return ""
}

// ListConfigs 返回所有可管理的配置文件，不读取运行时 JSON 内容。
func ListConfigs(options Options) ([]ConfigDocument, error) {
	if err := options.validate(); err != nil {
		return nil, err
	}
	result := make([]ConfigDocument, 0)
	result = append(result, ConfigDocument{ID: "inbound", Filename: "inbound.json", Category: "inbound", Editable: true})
	sections := []string{"backend", "root_policy", "app", "ebpf", "tun"}
	if options.Platform == platform.Linux {
		sections = []string{"backend", "app", "ebpf", "tun"}
	} else if options.Platform == platform.Windows {
		sections = []string{"app", "tun"}
	}
	for _, section := range sections {
		result = append(result, ConfigDocument{ID: "inbound/" + section, Filename: section, Category: "inbound", Editable: true, Section: section})
	}
	if _, err := os.Stat(paths.SingBoxConfig(options.SingBoxDir)); err == nil {
		result = append(result, ConfigDocument{ID: "singbox/config.json", Filename: "config.json", Category: "config", Editable: true})
		for _, section := range configSections {
			result = append(result, ConfigDocument{ID: "singbox/" + section, Filename: section, Category: "config", Editable: true, Section: section})
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	info, err := os.Stat(paths.RuntimeConfig(options.RuntimeDir))
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if err == nil && info.Mode().IsRegular() {
		result = append(result, ConfigDocument{
			ID: "runtime/" + paths.RuntimeConfigName, Filename: paths.RuntimeConfigName, Category: "runtime", Editable: false,
		})
	}
	return result, nil
}

// ReadConfig 读取一个配置文件并保留原始文本。
func ReadConfig(options Options, target string) (map[string]string, error) {
	path, err := ResolveConfig(options, target)
	if err != nil {
		return nil, err
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	// 运行配置可在服务重载期间读取，不能返回本次登录的临时密钥。
	if strings.HasPrefix(target, "runtime/") && bytes.Contains(content, []byte(`"auth_key"`)) {
		content, err = withTailscaleKey(content, TailscaleLogin{})
		if err != nil {
			return nil, err
		}
	}
	if section := configSection(target); section != "" {
		object, err := configObject(content)
		if err != nil {
			return nil, err
		}
		content, err = sectionContent(object, section)
		if err != nil {
			return nil, err
		}
	}
	return configSnapshot(target, content), nil
}

func configSnapshot(target string, content []byte) map[string]string {
	return map[string]string{"target": target, "content": string(content), "revision": configRevision(content)}
}

// ValidConfigSections 仅接受主配置已开放的独立分区。
func ValidConfigSections(names []string) bool {
	for i, name := range names {
		if !slices.Contains(configSections, name) || slices.Contains(names[:i], name) {
			return false
		}
	}
	return len(names) > 0
}

// ReadSections 从同一份主配置取出多个分区，各自的修订标识仍可用于单独提交。
func ReadSections(options Options, names []string) (map[string]map[string]string, error) {
	content, err := os.ReadFile(paths.SingBoxConfig(options.SingBoxDir))
	if err != nil {
		return nil, err
	}
	object, err := configObject(content)
	if err != nil {
		return nil, err
	}
	result := make(map[string]map[string]string, len(names))
	for _, name := range names {
		part, err := sectionContent(object, name)
		if err != nil {
			return nil, err
		}
		result[name] = configSnapshot("singbox/"+name, part)
	}
	return result, nil
}

func configRevision(content []byte) string {
	return fmt.Sprintf("%x", sha256.Sum256(content))
}

func configObject(content []byte) (map[string]jsontext.Value, error) {
	var object map[string]jsontext.Value
	if err := json.Unmarshal(content, &object); err != nil {
		return nil, fmt.Errorf("配置必须是有效 JSON 对象: %w", err)
	}
	if object == nil {
		return nil, errors.New("配置必须是 JSON 对象，不能为 null")
	}
	return object, nil
}

func sectionContent(object map[string]jsontext.Value, section string) ([]byte, error) {
	fragment := make(map[string]jsontext.Value)
	if value, exists := object[section]; exists {
		fragment[section] = value
	}
	return json.Marshal(fragment, json.Deterministic(true), jsontext.WithIndent("  "))
}

// ResolveConfig 将客户端配置 ID 安全解析为模块内文件。
func ResolveConfig(options Options, target string) (string, error) {
	if options.Platform.Desktop() {
		switch target {
		case "inbound/backend", "inbound/ebpf":
			if options.Platform == platform.Windows {
				return "", errors.New("Windows 仅支持 TUN")
			}
		case "inbound/root_policy":
			return "", errors.New("桌面端不支持此配置分区")
		}
	}
	switch target {
	case "netproxy", "netproxy/api", "netproxy/wifi", "netproxy/auto_start", "netproxy/traffic_statistics", "netproxy/last_tailscale_control_url":
		return options.HostConfig, nil
	case "inbound", "inbound/backend", "inbound/root_policy", "inbound/app", "inbound/ebpf", "inbound/tun":
		return options.InboundConfig, nil
	case "singbox/config.json":
		return paths.SingBoxConfig(options.SingBoxDir), nil
	}
	if configSection(target) != "" {
		return paths.SingBoxConfig(options.SingBoxDir), nil
	}
	if target == "runtime/"+paths.RuntimeConfigName {
		return paths.RuntimeConfig(options.RuntimeDir), nil
	}
	return "", errors.New("不支持的配置目标")
}
