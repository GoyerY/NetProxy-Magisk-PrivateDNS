package host

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"os"
	"strings"
	"unicode"

	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/config"
	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/serviceapi"
)

type TailscaleLogin struct {
	ControlURL string
	Key        string
}

func (login TailscaleLogin) Valid() bool {
	key := login.Key
	if key == "" || len(key) > 4096 || strings.ContainsFunc(key, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return false
	}
	if !config.ValidTailscaleControlURL(login.ControlURL) {
		return false
	}
	if config.OfficialTailscaleControl(login.ControlURL) {
		return strings.HasPrefix(key, "tskey-auth-") && len(key) > len("tskey-auth-")
	}
	return true
}

// LoginTailscale 在生命周期锁内确认端点未登录，避免用新密钥替换已连接的账号。
func LoginTailscale(ctx context.Context, options Options, login TailscaleLogin) error {
	options, release, err := lockConfigApply(ctx, options, options.HostConfig, false)
	if err != nil {
		return err
	}
	defer release()
	client, err := options.ServiceAPI.Client()
	if err != nil {
		return err
	}
	defer client.Close()
	status, err := client.Tailscale(ctx)
	if err != nil {
		return err
	}
	switch status.State {
	case "NeedsLogin", "Starting", "Stopped":
		return reloadTransaction(ctx, options, login)
	default:
		return errors.New("请先退出当前 Tailscale 账号")
	}
}

// Service API 仅支持交互式重新认证。密钥只供这次重载读取，不进入主配置或事务快照。
func stageTailscaleKey(path string, login TailscaleLogin) (func() error, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	temporary, err := withTailscaleKey(content, login)
	if err != nil {
		return nil, err
	}
	if err := writeConfigAtomic(path, temporary, 0o600); err != nil {
		return nil, err
	}
	return func() error { return writeConfigAtomic(path, content, 0o600) }, nil
}

func withTailscaleKey(content []byte, login TailscaleLogin) ([]byte, error) {
	doc, err := configObject(content)
	if err != nil {
		return nil, err
	}
	var endpoints []map[string]jsontext.Value
	if doc["endpoints"] != nil {
		if err := json.Unmarshal(doc["endpoints"], &endpoints); err != nil {
			return nil, err
		}
	}
	for _, ep := range endpoints {
		if string(ep["type"]) != `"tailscale"` || string(ep["tag"]) != `"`+serviceapi.TailscaleTag+`"` {
			continue
		}
		if login.Key == "" {
			delete(ep, "auth_key")
		} else {
			// 以本次实际加载的端点为准，不能把密钥发给另一管理端刚切换的服务器。
			var control string
			if raw := ep["control_url"]; raw != nil && json.Unmarshal(raw, &control) != nil {
				return nil, errors.New("无效的 Tailscale 控制服务器")
			}
			if !login.Valid() || control != login.ControlURL || ep["auth_key"] != nil {
				return nil, errors.New("Tailscale 端点或认证密钥不匹配")
			}
			ep["auth_key"], err = json.Marshal(login.Key)
			if err != nil {
				return nil, err
			}
		}
		doc["endpoints"], err = json.Marshal(endpoints, json.Deterministic(true))
		if err != nil {
			return nil, err
		}
		return json.Marshal(doc, json.Deterministic(true), jsontext.WithIndent("  "))
	}
	if login.Key == "" {
		return content, nil
	}
	return nil, errors.New("未启用受管 Tailscale 端点")
}
