package httpapi

import (
	"context"
	json "encoding/json/v2"
	"errors"
	"net/http"
	"os"
	"time"

	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/contract"
	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/inbound"
)

func (s *Server) fail(w http.ResponseWriter, ctx context.Context, err error) {
	response := contract.Failure(ctx, err)
	writeResult(w, failureStatus(response.Code, err), response)
}

func failureStatus(code string, err error) int {
	if value, ok := errors.AsType[*contract.Error](err); ok && value.HTTPStatus != 0 {
		return value.HTTPStatus
	}
	if _, ok := errors.AsType[*inbound.ValidationError](err); ok {
		return http.StatusUnprocessableEntity
	}
	switch code {
	case "api.invalid_request", "api.query_invalid", "policy.invalid":
		return http.StatusBadRequest
	case "config.conflict", "subscription.conflict", "subscription.busy", "api.busy", "catalog.provider_in_use", "catalog.provider_conflict", "policy.core_changed":
		return http.StatusConflict
	case "app.icon.not_found", "policy.group_not_found", "policy.member_not_found":
		return http.StatusNotFound
	case "api.timeout":
		return http.StatusGatewayTimeout
	case "api.canceled", "subscription.canceled":
		return http.StatusRequestTimeout
	case "tailscale.unavailable", "connections.unavailable", "update.unavailable", "node.runtime_sync_failed", "mode.runtime_sync_failed", "subscription.runtime_sync_failed", "policy.api_failed", "policy.outcome_unknown":
		return http.StatusBadGateway
	case "subscription.invalid_target", "subscription.invalid_group", "subscription.read_only", "subscription.interval_too_short",
		"subscription.edit_invalid", "subscription.proxy_mode_invalid", "subscription.timeout_invalid", "subscription.text_invalid", "mode.invalid", "mode.unavailable",
		"tun.routing_mark_conflict", "ebpf.status_invalid", "ebpf.unsupported", "network.direct_route_required", "policy.not_selectable", "policy.config_invalid", "catalog.provider_missing":
		return http.StatusUnprocessableEntity
	default:
		if errors.Is(err, os.ErrNotExist) {
			return http.StatusNotFound
		}
		return http.StatusInternalServerError
	}
}

func writeResult(w http.ResponseWriter, status int, response contract.Result) {
	if status >= 400 {
		w.Header().Set("Connection", "close")
		// 拒绝请求后不再等待正文，避免自动 drain 被未鉴权慢客户端占住。
		_ = http.NewResponseController(w).SetReadDeadline(time.Now())
	}
	content, err := json.Marshal(response, json.Deterministic(true))
	if err != nil {
		status = http.StatusInternalServerError
		content = []byte(`{"schema":1,"ok":false,"code":"api.encode_failed","message":"管理接口响应编码失败","data":null}`)
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(15 * time.Second))
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(append(content, '\n'))
}
