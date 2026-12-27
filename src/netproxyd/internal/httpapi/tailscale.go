package httpapi

import (
	"context"
	"net/http"
	"strings"

	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/contract"
	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/host"
)

func (s *Server) tailscale(ctx context.Context, r *http.Request) (contract.Result, error) {
	unavailable := &contract.Error{Code: "tailscale.unavailable", Message: "无法访问 Tailscale，请确认已启用组网并启动服务"}
	if r.Method == http.MethodPost && r.Body != nil && r.Body != http.NoBody {
		var input struct {
			Key        *string `json:"auth_key"`
			ControlURL string  `json:"control_url"`
		}
		if err := resourceDecode(r, &input); err != nil {
			return contract.Result{}, err
		}
		if input.Key == nil && input.ControlURL != "" {
			return contract.Result{}, invalid("仅认证密钥登录可指定控制服务器")
		}
		if input.Key != nil {
			login := host.TailscaleLogin{Key: strings.TrimSpace(*input.Key), ControlURL: input.ControlURL}
			if !login.Valid() {
				return contract.Result{}, invalid("请填写有效的 Tailscale 控制服务器和认证密钥")
			}
			if err := host.LoginTailscale(ctx, s.options, login); err != nil {
				return contract.Result{}, unavailable
			}
			return tailscaleAccepted(), nil
		}
	} else if err := resourceEmptyRequest(r); err != nil {
		return contract.Result{}, err
	}
	client, err := s.activity.Connect(ctx)
	if err != nil {
		return contract.Result{}, unavailable
	}
	defer client.Close()
	if r.Method == http.MethodGet {
		status, err := client.Tailscale(ctx)
		if err != nil {
			return contract.Result{}, unavailable
		}
		return contract.Success("tailscale.status", "组网状态", status), nil
	}
	login := r.Method == http.MethodPost
	if err := client.TailscaleSession(ctx, login); err != nil {
		return contract.Result{}, unavailable
	}
	return tailscaleAccepted(), nil
}

func tailscaleAccepted() contract.Result {
	return contract.Success("tailscale.session", "已提交组网会话操作", map[string]bool{"accepted": true})
}
