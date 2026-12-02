package usageanomaly

import (
	"math"
	"sort"
)

// ActivitySummary 一个用户今天的请求节奏与平时的对比（RPM、非流式占比、平均输入）。
// 看板用户表和检测共用。
type ActivitySummary struct {
	BaselineReady bool `json:"baseline_ready"` // 近 ActivityBaselineDays 天有请求的天数够

	PeakRPM     float64 `json:"peak_rpm"`     // 今天连续 30 分钟平均 RPM 的最高值
	PeakAt      int64   `json:"peak_at"`      // 该窗口的起点
	BaselineRPM float64 `json:"baseline_rpm"` // 平时同样长度窗口的分位数（RPMBaselinePercentile）
	RPMSpike    bool    `json:"rpm_spike"`

	BaselineStreamless float64 `json:"baseline_streamless"` // 平时非流式占比
	BaselineAvgPrompt  float64 `json:"baseline_avg_prompt"` // 平时平均每次输入 token

	DistillLike       bool    `json:"distill_like"`
	DistillAt         int64   `json:"distill_at,omitempty"` // 像蒸馏的窗口里请求最多的那个的起点
	DistillRPM        float64 `json:"distill_rpm,omitempty"`
	DistillStreamless float64 `json:"distill_streamless,omitempty"`
	DistillAvgPrompt  float64 `json:"distill_avg_prompt,omitempty"`
	DistillWindows    int     `json:"distill_windows,omitempty"` // 今天有多少个 10 分钟窗口符合
}

type activityWindow struct {
	start  int64
	count  int64
	stream int64
	prompt int64
}

func (w activityWindow) rpm(minutes float64) float64 {
	return float64(w.count) / minutes
}

func (w activityWindow) streamless() float64 {
	if w.count == 0 {
		return 0
	}
	return 1 - float64(w.stream)/float64(w.count)
}

func (w activityWindow) avgPrompt() float64 {
	if w.count == 0 {
		return 0
	}
	return float64(w.prompt) / float64(w.count)
}

// SummarizeActivity 按用户汇总请求节奏。rows 需覆盖 [今天 0 点 - ActivityBaselineDays 天, now]。
func SummarizeActivity(cfg Config, todayStart int64, rows []Activity) map[int]ActivitySummary {
	baseStart := todayStart - int64(cfg.ActivityBaselineDays)*86400
	byUser := map[int]map[int64]Activity{}
	for _, r := range rows {
		if r.Count <= 0 || r.Bucket < baseStart {
			continue
		}
		buckets := byUser[r.UserID]
		if buckets == nil {
			buckets = map[int64]Activity{}
			byUser[r.UserID] = buckets
		}
		b := buckets[r.Bucket]
		b.Count += r.Count
		b.Stream += r.Stream
		b.PromptTokens += r.PromptTokens
		buckets[r.Bucket] = b
	}

	span := int64(max(cfg.RPMWindowBuckets, 1))
	minutes := float64(span*ActivityBucketSeconds) / 60
	out := make(map[int]ActivitySummary, len(byUser))
	for uid, buckets := range byUser {
		// 所有至少含一个有请求的桶的窗口，按窗口起点索引
		windowStarts := map[int64]bool{}
		var base activityWindow
		baseDays := map[int64]bool{}
		for start, b := range buckets {
			for k := int64(0); k < span; k++ {
				windowStarts[start-k*ActivityBucketSeconds] = true
			}
			if start < todayStart {
				base.count += b.Count
				base.stream += b.Stream
				base.prompt += b.PromptTokens
				baseDays[(todayStart-start+86399)/86400] = true
			}
		}
		var baseCounts []float64
		var today []activityWindow
		for start := range windowStarts {
			w := activityWindow{start: start}
			for k := int64(0); k < span; k++ {
				b := buckets[start+k*ActivityBucketSeconds]
				w.count += b.Count
				w.stream += b.Stream
				w.prompt += b.PromptTokens
			}
			if start+span*ActivityBucketSeconds <= todayStart {
				baseCounts = append(baseCounts, float64(w.count))
			} else if start >= todayStart {
				today = append(today, w)
			}
		}

		s := ActivitySummary{
			BaselineReady:      len(baseDays) >= cfg.MinBaselineActiveDays,
			BaselineRPM:        round2(percentile(baseCounts, cfg.RPMBaselinePercentile) / minutes),
			BaselineStreamless: round2(base.streamless()),
			BaselineAvgPrompt:  math.Round(base.avgPrompt()),
		}
		sort.Slice(today, func(i, j int) bool { return today[i].start < today[j].start })
		var peak, distill activityWindow
		for _, w := range today {
			if w.count > peak.count {
				peak = w
			}
			if !s.BaselineReady || w.rpm(minutes) < cfg.DistillMinRPM {
				continue
			}
			if w.streamless() >= cfg.DistillStreamlessShare &&
				s.BaselineStreamless <= cfg.DistillBaselineStreamlessMax &&
				w.avgPrompt() <= base.avgPrompt()*cfg.DistillPromptRatio {
				s.DistillWindows++
				if w.count > distill.count {
					distill = w
				}
			}
		}
		if peak.count > 0 {
			s.PeakRPM = round2(peak.rpm(minutes))
			s.PeakAt = peak.start
		}
		s.RPMSpike = s.BaselineReady && s.PeakRPM >= cfg.RPMSpikeMin && s.PeakRPM >= s.BaselineRPM*cfg.RPMSpikeRatio
		if s.DistillWindows > 0 {
			s.DistillLike = true
			s.DistillAt = distill.start
			s.DistillRPM = round2(distill.rpm(minutes))
			s.DistillStreamless = round2(distill.streamless())
			s.DistillAvgPrompt = math.Round(distill.avgPrompt())
		}
		out[uid] = s
	}
	return out
}

// percentile 线性插值分位数（与 numpy 默认口径一致）。
func percentile(values []float64, p float64) float64 {
	if len(values) == 0 {
		return 0
	}
	s := append([]float64(nil), values...)
	sort.Float64s(s)
	pos := p * float64(len(s)-1)
	lo := int(math.Floor(pos))
	hi := int(math.Ceil(pos))
	return s[lo] + (s[hi]-s[lo])*(pos-float64(lo))
}
