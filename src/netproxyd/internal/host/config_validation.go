package host

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/inbound"
	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/paths"
	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/serviceapi"
	"github.com/sagernet/sing-box/option"
)

func validateInboundTree(ctx context.Context, options Options, candidate string, content []byte, section string) error {
	if options.Platform.Desktop() || section == "backend" || section == "root_policy" || section == "app" {
		if _, err := inbound.ParseFor(content, options.Platform); err != nil {
			return err
		}
	} else if err := inbound.Validate(content, section); err != nil {
		return err
	}
	temporary, err := paths.New(options.Home).CheckDir()
	if err != nil {
		return err
	}
	defer os.RemoveAll(temporary)
	checkOptions := options
	checkOptions.RuntimeDir = temporary
	checkOptions.InboundConfig = candidate
	prepared, err := Prepare(ctx, checkOptions)
	if err != nil {
		return err
	}
	return checkPreparedConfiguration(ctx, checkOptions, prepared)
}

func prepareManagedConfig(options Options, config *inbound.Config) error {
	content, err := os.ReadFile(paths.SingBoxConfig(options.SingBoxDir))
	if err != nil {
		return err
	}
	object, err := configObject(content)
	if err != nil {
		return err
	}
	if raw, exists := object["log"]; exists {
		var log option.LogOptions
		if err := json.Unmarshal(raw, &log); err != nil {
			return fmt.Errorf("日志配置无效: %w", err)
		}
		if log.Output != "" && log.Output != "stderr" {
			return errors.New(`log.output 必须为 "stderr"；核心日志由模块统一写入 logs/sing-box.log`)
		}
	}
	var configured []struct {
		Type string `json:"type"`
		Tag  string `json:"tag"`
	}
	if raw, exists := object["inbounds"]; exists {
		if err := json.Unmarshal(raw, &configured); err != nil {
			return err
		}
	}
	for _, entry := range configured {
		if entry.Type == "ebpf" || entry.Type == "tun" || entry.Tag == inbound.Tag {
			return &inbound.ValidationError{Diagnostics: []inbound.Diagnostic{{Level: "error", Code: "inbound.static_conflict", Field: "inbounds", Message: "主配置不能重复定义受管 eBPF/TUN 入站或占用 netproxy-in 标签"}}}
		}
	}
	if config.Backend == "ebpf" && object["endpoints"] != nil {
		var endpoints []struct {
			Type         string `json:"type"`
			Tag          string `json:"tag"`
			AcceptRoutes bool   `json:"accept_routes"`
		}
		if err := json.Unmarshal(object["endpoints"], &endpoints); err != nil {
			return err
		}
		for _, endpoint := range endpoints {
			if endpoint.Type == "tailscale" && endpoint.Tag == serviceapi.TailscaleTag {
				return config.CaptureTailnet(endpoint.AcceptRoutes)
			}
		}
	}
	if config.Backend != "tun" {
		return nil
	}
	var route struct {
		AutoDetectInterface bool          `json:"auto_detect_interface"`
		DefaultInterface    string        `json:"default_interface"`
		DefaultMark         option.FwMark `json:"default_mark"`
	}
	if raw, exists := object["route"]; exists {
		if err := json.Unmarshal(raw, &route); err != nil {
			return err
		}
	}
	if !route.AutoDetectInterface && route.DefaultInterface == "" {
		return &inbound.ValidationError{Diagnostics: []inbound.Diagnostic{{Level: "error", Code: "tun.interface_required", Field: "route", Message: "TUN 需要 route.auto_detect_interface 或 route.default_interface 防止出口回环"}}}
	}
	if !config.RedirectEnabled() {
		return nil
	}
	if route.DefaultMark != 0 {
		return tunRoutingMarkConflict("route.default_mark")
	}
	for _, key := range []string{"outbounds", "endpoints", "http_clients"} {
		if raw, exists := object[key]; exists {
			var entries []jsontext.Value
			if err := json.Unmarshal(raw, &entries); err != nil {
				return err
			}
			for _, entry := range entries {
				if err := validateTUNDialerMark(entry, key+".routing_mark"); err != nil {
					return err
				}
			}
		}
	}
	if raw, exists := object["dns"]; exists {
		var dns struct {
			Servers []jsontext.Value `json:"servers"`
		}
		if err := json.Unmarshal(raw, &dns); err != nil {
			return err
		}
		for _, entry := range dns.Servers {
			if err := validateTUNDialerMark(entry, "dns.servers.routing_mark"); err != nil {
				return err
			}
		}
	}
	if raw, exists := object["ntp"]; exists {
		if err := validateTUNDialerMark(raw, "ntp.routing_mark"); err != nil {
			return err
		}
	}
	return nil
}

func validateTUNDialerMark(content []byte, field string) error {
	var dialer struct {
		RoutingMark option.FwMark `json:"routing_mark"`
	}
	if err := json.Unmarshal(content, &dialer); err != nil {
		return err
	}
	if dialer.RoutingMark != 0 {
		return tunRoutingMarkConflict(field)
	}
	return nil
}

func tunRoutingMarkConflict(field string) error {
	// 上游在首次拨号才执行冲突检查，check 通过不能证明此组合可运行。
	return &inbound.ValidationError{Diagnostics: []inbound.Diagnostic{{Level: "error", Code: "tun.routing_mark_conflict", Field: field, Message: "TUN auto_redirect 不能与 default_mark 或 routing_mark 同时使用"}}}
}

// validateSingBoxTree 在临时配置树中检查候选静态配置，避免直接覆盖用户正在使用的文件。
func validateSingBoxTree(ctx context.Context, options Options, candidate string) error {
	temporary, err := paths.New(options.Home).CheckDir()
	if err != nil {
		return err
	}
	defer os.RemoveAll(temporary)
	if err := copyDirectory(paths.SingBoxRulesDir(options.SingBoxDir), paths.SingBoxRulesDir(temporary)); err != nil {
		return err
	}
	candidatePath := paths.SingBoxConfig(temporary)
	if err := copyFile(candidatePath, candidate, 0o600); err != nil {
		return err
	}
	checkOptions := options
	checkOptions.RuntimeDir = filepath.Join(temporary, "runtime")
	checkOptions.SingBoxDir = temporary
	prepared, err := Prepare(ctx, checkOptions)
	if err != nil {
		return err
	}
	return checkPreparedConfiguration(ctx, checkOptions, prepared)
}

func copyDirectory(source, destination string) error {
	info, err := os.Stat(source)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("不是配置目录: %s", source)
	}
	return filepath.WalkDir(source, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		relative, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		target := filepath.Join(destination, relative)
		if entry.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("规则资源不是普通文件: %s", path)
		}
		return copyFile(target, path, 0o600)
	})
}

func copyFile(destination, source string, mode fs.FileMode) error {
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Chmod(mode), out.Close())
}
