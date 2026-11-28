// Package config 加载 tp-agt 配置（cfg.yml）。
//
// 与 api-gate 不同：tp-agt 直连 OpenAI 兼容 API，内置 Anthropic→OpenAI 转换，
// 不再需要独立的 api-gate。
package config

import (
	"fmt"
	"os"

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

	return cfg, nil
}
