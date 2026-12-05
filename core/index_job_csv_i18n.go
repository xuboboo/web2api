package core

import "strings"

// CSVStyle selects the spreadsheet rendering of an index-check job result.
// The default is Chinese for humans; CSVRaw preserves the original machine-facing
// field names and enum values for automation (format=csv&lang=en).
type CSVStyle int

const (
	CSVChinese CSVStyle = iota
	CSVRaw
)

func csvStyleFrom(styles []CSVStyle) CSVStyle {
	if len(styles) > 0 {
		return styles[0]
	}
	return CSVChinese
}

var csvEngineLabels = map[string]string{
	"baidu": "百度",
	"bing":  "必应",
	"sogou": "搜狗",
	"so360": "360搜索",
	"360":   "360搜索",
}

func csvEngineLabel(engine string) string {
	if label, ok := csvEngineLabels[strings.ToLower(strings.TrimSpace(engine))]; ok {
		return label
	}
	return engine
}

var csvMatchLabels = map[string]string{
	IndexMatchExact: "精确匹配",
	IndexMatchNone:  "无",
	"partial":       "部分匹配",
}

func csvMatchLabel(code string) string {
	if code == "" {
		return "—"
	}
	if label, ok := csvMatchLabels[code]; ok {
		return label
	}
	return "未知匹配（" + code + "）"
}

var csvErrorLabels = map[string]string{
	"captcha_detected":      "验证码/反爬拦截",
	"captcha":               "验证码/反爬拦截",
	"blocked":               "被搜索引擎拦截",
	"search_timeout":        "搜索超时",
	"proxy_auth":            "代理认证失败",
	"proxy_connect":         "代理连接失败",
	"proxy_timeout":         "代理请求超时",
	"proxy_unavailable":     "代理不可用",
	"parser_failure":        "结果解析失败",
	"engine_internal":       "引擎内部错误",
	"not_implemented":       "该引擎不支持此能力",
	"all_engines_failed":    "所有引擎均失败",
	"circuit_open":          "引擎熔断器已开启",
	"engine_queue_exceeded": "引擎排队超时",
	"request_timeout":       "请求超时",
	"request_canceled":      "请求已取消",
	"engine_cooldown":       "引擎冷却中",
}

func csvErrorLabel(code string) string {
	if strings.TrimSpace(code) == "" {
		return "—"
	}
	if label, ok := csvErrorLabels[code]; ok {
		return label + "（" + code + "）"
	}
	return "未知错误（" + code + "）"
}

func csvChineseHeader(engines []string) []string {
	header := []string{"待查网址"}
	for _, engine := range engines {
		label := csvEngineLabel(engine)
		header = append(header,
			label+"-收录状态",
			label+"-匹配方式",
			label+"-命中网址",
			label+"-结果数",
			label+"-错误",
		)
	}
	return header
}

func csvRawHeader(engines []string) []string {
	header := []string{"url"}
	for _, engine := range engines {
		header = append(header, engine+"_indexed", engine+"_match", engine+"_matched_result_url", engine+"_total_results", engine+"_error")
	}
	return header
}
