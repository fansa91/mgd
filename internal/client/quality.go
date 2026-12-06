package client

import (
	"fmt"
	"sort"
	"strings"

	"github.com/guohuiyuan/music-lib/model"
)

// quality.go 提供「音质自动降级」所需的阶梯推导。
//
// 背景：ListQualityOptions 已经拿到每档的 VIP 标记与真实格式，但
// GetSongURL 只按用户指定的单一音质去取链 —— 指定了 hires/atmos 又没 VIP
// 时直接就失败了，没有任何重试。kugou 里有手写的降级，别的平台没有。
//
// 做法：不在代码里硬编码每个平台的降级链（那会随平台音质政策失效），
// 而是从当前平台「真实声明的可用档位」推导出降级顺序 —— 只要目标档位
// 存在且不是最低档，就沿着该档位在服务端列表里的位置逐级往下走。

// QualityStep 是降级阶梯里的一档。
type QualityStep struct {
	// Name 是本项目配置文件/命令行里用的名字（如 "flac" / "hires" / "320"）。
	// 用 ServicQuality 而非 music-lib 的 AudioQuality，因为 CLI 与 cfg 都用前者。
	Name string
	// Label 来自平台的档位标签（如 "FLAC (Hi-Res)"），仅用于日志。
	Label string
	// VIP 为真时这一档需要付费/登录，降级日志里标出来便于用户判断。
	VIP bool
	// Rank 是档位在平台列表中的位置。music-lib 的 ListQualityOptions 一律
	// **最高档在前**（index 0 最好，往后逐级降低），所以「降级」= Rank 递增。
	Rank int
}

// QualityLadder 返回从 requested 开始、按平台真实可用档位降序排列的降级阶梯。
//
// 阶梯包含 requested 本身（第一个尝试的就是用户原话），随后是比它低的各档。
// 只包含当前平台 ListQualityOptions 里真实存在的档位 —— 平台没声明等于
// 拿不到，硬试只会浪费一次请求。
//
// m.quality 会被 SetQuality 改成失败档位再调 GetSongURL，因此本函数只读
// m.platform，不依赖 m.quality。
func (m *MusicLib) QualityLadder(requested string) []QualityStep {
	if m == nil {
		return nil
	}
	opts := m.ListQualityOptions()
	if len(opts) == 0 {
		return nil
	}
	// 归一化请求音质：把 CLI 习惯写法（128 / flac / hires）折成 music-lib 的
	// 规范值，否则 "flac" 匹配不到 "lossless"。
	want := normalizeToLibQ(requested)
	rankOf := make(map[model.AudioQuality]int, len(opts))
	vipOf := make(map[model.AudioQuality]bool, len(opts))
	labelOf := make(map[model.AudioQuality]string, len(opts))
	for i, o := range opts {
		q := model.AudioQuality(strings.ToLower(string(o.Value)))
		rankOf[q] = i
		vipOf[q] = o.VIP
		labelOf[q] = o.Label
	}
	startRank, ok := rankOf[want]
	if !ok {
		// 平台没有这一档：从最高档开始（能拿到的「最好」），
		// 请求 unknown 档位时比报错更符合用户预期。
		startRank = len(opts) - 1
	}
	// 列表最高档在前，所以降级 = 顺着索引往后走：startRank → startRank+1 → …
	steps := make([]QualityStep, 0, len(opts)-startRank)
	seen := make(map[string]bool, len(opts))
	for r := startRank; r < len(opts); r++ {
		for v, rr := range rankOf {
			if rr != r {
				continue
			}
			name := libQToCLIName(string(v))
			// 多个 lib 档位折叠成同一个 CLI 名（如 high/higher 都是 "320"）时只保留第一档，
			// 否则阶梯里出现重复名，调用方按名 SetQuality 会白试一遍同一档。
			if seen[name] {
				continue
			}
			seen[name] = true
			steps = append(steps, QualityStep{
				Name:  name,
				Label: labelOf[v],
				VIP:   vipOf[v],
				Rank:  r,
			})
		}
	}
	return steps
}

// QualityLadderFor 是 QualityLadder 的免实例版本（不需要可用客户端时，
// 例如先给用户展示降级计划）。
func QualityLadderFor(platform, requested string) []QualityStep {
	return NewMusicLib(platform, "", "").QualityLadder(requested)
}

// QualityLadderText 渲染降级阶梯为用户可读的一行，例如:
//
//	hires(VIP) → lossless → high → standard
func QualityLadderText(steps []QualityStep) string {
	if len(steps) == 0 {
		return "(无可用档位)"
	}
	parts := make([]string, 0, len(steps))
	for i, s := range steps {
		t := s.Label
		if t == "" {
			t = s.Name
		}
		if s.VIP {
			t += "(VIP)"
		}
		if i == 0 {
			t += "← 指定"
		}
		parts = append(parts, t)
	}
	return joinWith(parts, " → ")
}

// QualityLadderNames 返回阶梯里的档位名字列表（按尝试顺序）。
// 供批量下载时按序尝试。
func QualityLadderNames(steps []QualityStep) []string {
	names := make([]string, 0, len(steps))
	for _, s := range steps {
		names = append(names, s.Name)
	}
	return names
}

// JumpToQuality 降级：把客户端的音质设成下一档，返回新的档位名。
// 只应在 ladder 的 Name 与当前档不同时调用。
func (m *MusicLib) JumpToQuality(name string) {
	if m == nil {
		return
	}
	m.SetQuality(name)
}

// DescendingQualityOptions 是 ListQualityOptions 的按档位降序版本。
// music-lib 返回的顺序未在文档中保证，调用方不应假设「第 0 项是最高档」。
func (m *MusicLib) DescendingQualityOptions() []model.AudioQualityOption {
	opts := m.ListQualityOptions()
	out := make([]model.AudioQualityOption, len(opts))
	copy(out, opts)
	sort.SliceStable(out, func(i, j int) bool {
		return qualityRank(out[i].Value) > qualityRank(out[j].Value)
	})
	return out
}

// qualityRank 把 music-lib 档位映射到一个可比较的数值。
// 档位语义从 model.AudioQuality 的定义推导，不自行发明新档位名。
func qualityRank(v model.AudioQuality) int {
	switch model.AudioQuality(strings.ToLower(string(v))) {
	case model.AudioQualityPreview:
		return 1
	case model.AudioQualityLow:
		return 2
	case model.AudioQualityStandard:
		return 3
	case model.AudioQualityHigher:
		return 4
	case model.AudioQualityHigh:
		return 5
	case model.AudioQualityUltra:
		return 6
	case model.AudioQualityLossless:
		return 7
	case model.AudioQualityVivid:
		return 8
	case model.AudioQualityAtmos51:
		return 9
	case model.AudioQualityAtmos:
		return 10
	case model.AudioQualitySpatial:
		return 11
	case model.AudioQualityHiRes:
		return 12
	case model.AudioQualityMaster:
		return 13
	default:
		return 0
	}
}

// normalizeToLibQ 把 CLI/配置文件的音质名归一化成 music-lib 规范值。
// 返回 AudioQualityAuto 表示无法识别（调用方按「最高档」处理）。
func normalizeToLibQ(q string) model.AudioQuality {
	if v, ok := model.NormalizeAudioQuality(q); ok {
		return v
	}
	return model.AudioQualityAuto
}

// libQToCLIName 把 music-lib 档位名翻译回 CLI 用的名字。
// 优先用 CLI 里已有的拼法（用户在 -quality 帮助里见过的），
// 没有对应写法时才回退到 music-lib 原名。
func libQToCLIName(lib string) string {
	switch model.AudioQuality(strings.ToLower(strings.TrimSpace(lib))) {
	case model.AudioQualityLow:
		return "128"
	case model.AudioQualityStandard:
		return "128"
	case model.AudioQualityHigher:
		return "320"
	case model.AudioQualityHigh:
		return "320"
	case model.AudioQualityLossless:
		return "flac"
	case model.AudioQualityHiRes:
		return "hires"
	case model.AudioQualityMaster:
		return "master"
	}
	return strings.ToLower(strings.TrimSpace(lib))
}

// joinWith 连接字符串（strings.Join 的薄封装，仅为了让上面少 import）。
func joinWith(parts []string, sep string) string {
	out := ""
	for i, p := range parts {
		if i > 0 {
			out += sep
		}
		out += p
	}
	return out
}

// FormatQualityFallbackLine 生成「音质已降级」的提示行，例如:
//
//	音质降级: hires(VIP) 取链失败，改用 lossless [FLAC]
func FormatQualityFallbackLine(from string, to QualityStep, reason error) string {
	label := to.Label
	if label == "" {
		label = to.Name
	}
	if to.VIP {
		label += "(VIP)"
	}
	out := fmt.Sprintf("⚠️  音质降级: %s 不可用，改用 %s", from, label)
	if reason != nil && reason.Error() != "" {
		out += fmt.Sprintf("（%v）", reason)
	}
	return out
}
