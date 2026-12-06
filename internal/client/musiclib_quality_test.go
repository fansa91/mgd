package client

import (
	"strings"
	"testing"

	"github.com/guohuiyuan/music-lib/model"
)

// TestMlNeteaseQualityRegression 回归测试：
// 网易云没有独立的 64k「low」档，music-lib 的 neteaseCandidateForQuality
// 不接受 AudioQualityLow。之前 mlNeteaseQuality 把 "128" 映射成 low，
// 导致所有网易云取链都报 "unsupported netease audio quality: low"。
func TestMlNeteaseQualityRegression(t *testing.T) {
	cases := []struct {
		in   string
		want model.AudioQuality
	}{
		{"128", model.AudioQualityStandard},
		{"128k", model.AudioQualityStandard},
		{"low", model.AudioQualityStandard},
		{"standard", model.AudioQualityStandard},
		{"320", model.AudioQualityHigh},
		{"320k", model.AudioQualityHigh},
		{"320high", model.AudioQualityHigher},
		{"higher", model.AudioQualityHigher},
		{"flac", model.AudioQualityLossless},
		{"lossless", model.AudioQualityLossless},
		{"high", model.AudioQualityHiRes},
		{"hires", model.AudioQualityHiRes},
		{"master", model.AudioQualityMaster},
		{"", model.AudioQualityStandard},
		{"unknown", model.AudioQualityStandard},
	}
	for _, c := range cases {
		got := mlNeteaseQuality(c.in)
		if got != string(c.want) {
			t.Errorf("mlNeteaseQuality(%q) = %q, want %q", c.in, got, string(c.want))
		}
		// 关键断言：网易云不支持 low 档，映射结果不能是 low。
		if got == string(model.AudioQualityLow) {
			t.Errorf("mlNeteaseQuality(%q) returned unsupported 'low' tier", c.in)
		}
	}
}

// TestMlQualityMappingsAllSupported 确认各平台映射出的档位都是 model 里的合法枚举。
func TestMlQualityMappingsAllSupported(t *testing.T) {
	mappers := map[string]func(string) string{
		"kugou":   mlKugouQuality,
		"kuwo":    mlKuwoQuality,
		"migu":    mlMiguQuality,
		"soda":    mlSodaQuality,
		"netease": mlNeteaseQuality,
		"qq":      mlQQQuality,
	}
	inputs := []string{"128", "320", "flac", "high", "", "bogus"}
	valid := map[string]bool{
		string(model.AudioQualityAuto):     true,
		string(model.AudioQualityPreview):  true,
		string(model.AudioQualityLow):      true,
		string(model.AudioQualityStandard): true,
		string(model.AudioQualityHigher):   true,
		string(model.AudioQualityHigh):     true,
		string(model.AudioQualityLossless): true,
		string(model.AudioQualityHiRes):    true,
		string(model.AudioQualityUltra):    true,
		string(model.AudioQualitySpatial):  true,
		string(model.AudioQualityVivid):    true,
		string(model.AudioQualityAtmos):    true,
		string(model.AudioQualityAtmos51):  true,
		string(model.AudioQualityMaster):   true,
	}
	for platform, fn := range mappers {
		for _, in := range inputs {
			got := fn(in)
			if !valid[got] {
				t.Errorf("%s mapper(%q) = %q, not a known AudioQuality", platform, in, got)
			}
			if strings.TrimSpace(got) == "" {
				t.Errorf("%s mapper(%q) returned empty", platform, in)
			}
		}
	}
}
