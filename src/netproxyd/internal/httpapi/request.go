package httpapi

import (
	"bytes"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/catalog"
	"github.com/NetProxy-Project/NetProxy/src/netproxyd/internal/contract"
)

func decodeRequest(r *http.Request, target any) error {
	return decodeRequestLimit(r, target, bodyLimit)
}

func decodeRequestLimit(r *http.Request, target any, limit int64) error {
	if media := strings.TrimSpace(strings.SplitN(r.Header.Get("Content-Type"), ";", 2)[0]); media != "application/json" {
		return &contract.Error{Code: "api.unsupported_media_type", Message: "请求正文必须为 application/json", HTTPStatus: http.StatusUnsupportedMediaType}
	}
	tooLarge := func() error {
		return &contract.Error{Code: "api.body_too_large", Message: "请求正文超出大小限制", HTTPStatus: http.StatusRequestEntityTooLarge}
	}
	if r.ContentLength > limit {
		return tooLarge()
	}
	var body bytes.Buffer
	if r.ContentLength > 0 {
		body.Grow(int(r.ContentLength) + bytes.MinRead)
	}
	if _, err := body.ReadFrom(io.LimitReader(r.Body, limit+1)); err != nil {
		return invalid("请求正文读取失败")
	}
	content := body.Bytes()
	if int64(len(content)) > limit {
		return tooLarge()
	}
	decoder := jsontext.NewDecoder(bytes.NewReader(content))
	token, err := decoder.ReadToken()
	if err != nil || token.Kind() != '{' {
		return invalid("请求正文必须为 JSON 对象")
	}
	for {
		token, err := decoder.ReadToken()
		if err == io.EOF {
			break
		}
		if err != nil || token.Kind() == 'n' {
			return invalid("请求 JSON 无效，字段不能为 null")
		}
	}
	if err := json.Unmarshal(content, target, json.RejectUnknownMembers(true)); err != nil {
		return invalid("请求 JSON 无效、字段类型错误或包含未知字段")
	}
	return nil
}

func invalid(message string) error {
	return &contract.Error{Code: "api.invalid_request", Message: message, HTTPStatus: http.StatusBadRequest}
}
func busy() error {
	return &contract.Error{Code: "api.busy", Message: "操作正在进行，请稍后再试", HTTPStatus: http.StatusConflict}
}

func resourceDecode(r *http.Request, target any) error {
	if _, err := resourceQuery(r); err != nil {
		return err
	}
	return decodeRequest(r, target)
}

func resourceEmptyRequest(r *http.Request) error {
	if _, err := resourceQuery(r); err != nil {
		return err
	}
	return resourceEmptyBody(r)
}

func resourceEmptyBody(r *http.Request) error {
	if r.Body == nil || r.Body == http.NoBody {
		return nil
	}
	return decodeRequest(r, &struct{}{})
}

func resourceQuery(r *http.Request, allowed ...string) (url.Values, error) {
	if r.URL.RawQuery == "" {
		return nil, nil
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return nil, invalid("查询参数无效")
	}
	for key, values := range query {
		if !slices.Contains(allowed, key) || len(values) != 1 {
			return nil, invalid("包含未知或重复的查询参数")
		}
	}
	return query, nil
}

func resourceGroupQuery(r *http.Request) (string, error) {
	query, err := resourceQuery(r, "group_id")
	if err != nil {
		return "", err
	}
	group := query.Get("group_id")
	return group, resourceGroupID(group, true)
}

func resourceNodeQuery(r *http.Request) (string, string, error) {
	query, err := resourceQuery(r, "group_id", "node_tag")
	if err != nil {
		return "", "", err
	}
	group, tag := query.Get("group_id"), query.Get("node_tag")
	return group, tag, resourceNodeTarget(group, tag)
}

func resourceNodeTarget(group, tag string) error {
	if err := resourceGroupID(group, false); err != nil {
		return err
	}
	if strings.TrimSpace(tag) == "" {
		return invalid("节点标签不能为空")
	}
	return nil
}

func resourceGroupID(group string, optional bool) error {
	if group == "" && optional || catalog.IsValidGroupID(group) {
		return nil
	}
	return invalid("分组 ID 无效")
}
