// Package config 加载 tp-agt 配置（cfg.yml）。
//
// 与 api-gate 不同：tp-agt 直连 OpenAI 兼容 API，内置 Anthropic→OpenAI 转换，
// 不再需要独立的 api-gate。
package config

import (
	"fmt"
	"net/url"
	"os"
	"strings"

	"gopkg.in/yaml.v3"
)

// LLMConfig 描述上游 OpenAI 兼容 API 及模型映射。
type LLMConfig struct {
	BaseURL       string `yaml:"base_url"`   // OpenAI 兼容 API 地址（如 http://192.168.1.104:17001）
	APIKey        string `yaml:"api_key"`    // 上游 API key
	Model         string `yaml:"model"`      // 默认模型
	OpusModel     string `yaml:"opus_model"` // 可留空，空则用 Model
	SonnetModel   string `yaml:"sonnet_model"`
	HaikuModel    string `yaml:"haiku_model"`
	SubagentModel string `yaml:"subagent_model"`
	EffortLevel   string `yaml:"effort_level"` // low|medium|high|xhigh|max
	TimeoutMS     int    `yaml:"timeout_ms"`   // 上游单请求超时（毫秒）
}

// Config 是 cfg.yml 的顶层结构。
type Config struct {
	LLM LLMConfig `yaml:"llm"`
}

// FindPath 依次查找配置：DP_CLI_CONFIG 环境变量 → ./cfg.yml → ./data/cfg.yml。
func FindPath() string {
	if p := os.Getenv("DP_CLI_CONFIG"); p != "" {
		return p
	}
	for _, p := range []string{"cfg.yml", "data/cfg.yml"} {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return "cfg.yml"
}

// Load 读取并解析 cfg.yml。
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("配置文件不存在: %s（可 cp cfg.yml.template cfg.yml）", path)
		}
		return nil, fmt.Errorf("读取配置 %s: %w", path, err)
	}

	cfg := &Config{}
	if err := yaml.Unmarshal(data, cfg); err != nil {
		return nil, fmt.Errorf("解析配置 %s: %w", path, err)
	}

	// 必填校验
	if cfg.LLM.BaseURL == "" {
		return nil, fmt.Errorf("缺少 llm.base_url（OpenAI 兼容 API 地址）")
	}
	if cfg.LLM.Model == "" {
		return nil, fmt.Errorf("缺少 llm.model（默认模型名）")
	}

	// 默认值
	if cfg.LLM.TimeoutMS == 0 {
		cfg.LLM.TimeoutMS = 600000
	}
	if cfg.LLM.EffortLevel == "" {
		cfg.LLM.EffortLevel = "max"
	}

	// 规范化 base_url：去尾部斜杠、自动补 /v1
	cfg.LLM.BaseURL = normalizeBaseURL(cfg.LLM.BaseURL)

	return cfg, nil
}

// EngineModel 返回给 Claude Code 引擎使用的模型名。
// 引擎用 "[1m]" 这类后缀识别上下文窗口，缺省会误判为短上下文并告警。
func (l *LLMConfig) EngineModel() string {
	return ensureContextSuffix(l.Model)
}

// EngineOpusModel / EngineSonnetModel / EngineHaikuModel / EngineSubagentModel
// 返回各档位给引擎用的模型名（带上下文后缀，留空回退到默认 model）。
func (l *LLMConfig) EngineOpusModel() string { return ensureContextSuffix(orStr(l.OpusModel, l.Model)) }
func (l *LLMConfig) EngineSonnetModel() string {
	return ensureContextSuffix(orStr(l.SonnetModel, l.Model))
}
func (l *LLMConfig) EngineHaikuModel() string {
	return ensureContextSuffix(orStr(l.HaikuModel, l.Model))
}
func (l *LLMConfig) EngineSubagentModel() string {
	return ensureContextSuffix(orStr(l.SubagentModel, l.Model))
}

// ensureContextSuffix 若模型名没有 "[1m]" 这类上下文后缀，则补上 "[1m]"。
func ensureContextSuffix(model string) string {
	if model == "" {
		return model
	}
	if strings.Contains(model, "[") {
		return model
	}
	return model + "[1m]"
}

func orStr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// normalizeBaseURL 规范化上游 OpenAI 兼容 API 地址：
//   - 去掉结尾的 "/"（避免拼出 //chat/completions）
//   - 若路径尚未以 /v1 结尾，则自动补上 /v1
//
// 这样用户写 "https://host/klzm-ai-proxy" 或 "https://host/klzm-ai-proxy/" 都能
// 正确得到 "https://host/klzm-ai-proxy/v1/chat/completions"。
func normalizeBaseURL(raw string) string {
	if raw == "" {
		return raw
	}
	s := strings.TrimRight(raw, "/")
	if s == "" {
		return raw
	}
	if strings.HasSuffix(s, "/v1") {
		return s
	}
	// 已有 /v1/xxx 或路径里明确含 /v1/ 时，保持原样
	u, err := url.Parse(s)
	if err == nil {
		if u.Path == "/v1" || strings.HasSuffix(u.Path, "/v1") {
			return s
		}
	}
	return s + "/v1"
}
