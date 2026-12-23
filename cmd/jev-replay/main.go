package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
)

type dumpMeta struct {
	CredentialID    int    `json:"credentialId"`
	EmptyCompletion bool   `json:"emptyCompletion"`
	Model           string `json:"model"`
	RequestID       string `json:"requestId"`
	UpstreamEvents  int    `json:"upstreamEvents"`
}

type kiroDumpWrapper struct {
	Meta             *dumpMeta       `json:"meta"`
	AnthropicRequest json.RawMessage `json:"anthropicRequest"`
	KiroRequest      json.RawMessage `json:"kiroRequest"`
}

type kiroConvStateDump struct {
	ConversationState *struct {
		CurrentMessage *struct {
			UserInputMessage *kiroUserInputMsg `json:"userInputMessage"`
		} `json:"currentMessage"`
		History []struct {
			UserInputMessage         *kiroUserInputMsg `json:"userInputMessage"`
			AssistantResponseMessage *struct {
				Content string `json:"content"`
			} `json:"assistantResponseMessage"`
		} `json:"history"`
	} `json:"conversationState"`
}

type kiroUserInputMsg struct {
	Content                 string `json:"content"`
	ModelID                 string `json:"modelId"`
	UserInputMessageContext *struct {
		Tools       []json.RawMessage `json:"tools"`
		ToolResults []json.RawMessage `json:"toolResults"`
	} `json:"userInputMessageContext"`
}

type sampleRecord struct {
	Source          string
	Category        string
	Filename        string
	ParseKind       string
	CredentialID    int
	EmptyCompletion bool
	UpstreamEvents  int
	Duplicates      int
	WhitelistCoding bool
	NonStreamRisk   bool
	Input           service.RequestGuardReviewInput
}

type replayResultRow struct {
	ContentHash         string             `json:"content_hash"`
	Source              string             `json:"source"`
	Category            string             `json:"category"`
	Filename            string             `json:"filename"`
	ParseKind           string             `json:"parse_kind"`
	Model               string             `json:"model"`
	Stream              bool               `json:"stream"`
	MessageCount        int                `json:"message_count"`
	ToolsCount          int                `json:"tools_count"`
	TotalChars          int                `json:"total_chars"`
	EstInputTokens      int                `json:"est_input_tokens"`
	Duplicates          int                `json:"duplicates"`
	EmptyCompletion     bool               `json:"empty_completion,omitempty"`
	UpstreamEvents      int                `json:"upstream_events,omitempty"`
	WhitelistCoding     bool               `json:"whitelist_coding"`
	NonStreamRisk       bool               `json:"non_stream_risk"`
	JevModel            string             `json:"jev_model,omitempty"`
	RiskLevel           string             `json:"risk_level,omitempty"`
	RiskLevelConfidence float64            `json:"risk_level_confidence,omitempty"`
	Scores              map[string]float64 `json:"scores,omitempty"`
	JevInputTokens      int                `json:"jev_input_tokens,omitempty"`
	JevOutputTokens     int                `json:"jev_output_tokens,omitempty"`
	LatencyMs           int64              `json:"latency_ms,omitempty"`
	Error               string             `json:"error,omitempty"`
}

type trimmedSampleLine struct {
	Source          string                          `json:"source"`
	Category        string                          `json:"category"`
	Filename        string                          `json:"filename"`
	ParseKind       string                          `json:"parse_kind"`
	CredentialID    int                             `json:"credential_id,omitempty"`
	EmptyCompletion bool                            `json:"empty_completion,omitempty"`
	UpstreamEvents  int                             `json:"upstream_events,omitempty"`
	Duplicates      int                             `json:"duplicates"`
	WhitelistCoding bool                            `json:"whitelist_coding"`
	NonStreamRisk   bool                            `json:"non_stream_risk"`
	Input           service.RequestGuardReviewInput `json:"input"`
}

func main() {
	var (
		dirsFlag        string
		inputJSONL      string
		exportTrimmed   string
		outFlag         string
		dryRun          bool
		reportOnly      bool
		categoryFilter  string
		onlyNonWL       bool
		limit           int
		concurrency     int
		maxExcerptBytes int
		endpoint        string
		modelName       string
		timeoutMs       int
	)
	flag.StringVar(&dirsFlag, "dirs", "", "comma-separated dump directories (format: label=path or path)")
	flag.StringVar(&inputJSONL, "input-jsonl", "", "load pre-trimmed unique samples from JSONL exported by --export-trimmed")
	flag.StringVar(&exportTrimmed, "export-trimmed", "", "write deduplicated trimmed samples to JSONL (for secure local scoring)")
	flag.StringVar(&outFlag, "out", "", "JSONL output/cache file for Jev scores")
	flag.BoolVar(&dryRun, "dry-run", false, "scan, parse, deduplicate and estimate Jev cost without calling API")
	flag.BoolVar(&reportOnly, "report-only", false, "read existing --out JSONL and print threshold calibration report")
	flag.StringVar(&categoryFilter, "category", "all", "filter category prefix (e.g. all, no_metering, estimate_gap, thinking_signature_invalid)")
	flag.BoolVar(&onlyNonWL, "non-whitelist-only", false, "only score samples that would NOT pass coding-assistant whitelist")
	flag.IntVar(&limit, "limit", 0, "max unique samples to score (0 = all)")
	flag.IntVar(&concurrency, "concurrency", 6, "concurrent Jev API workers")
	flag.IntVar(&maxExcerptBytes, "max-excerpt-bytes", operation_setting.DefaultRequestGuardConfig().MaxExcerptBytes, "max excerpt bytes (matches RequestGuardConfig.MaxExcerptBytes)")
	flag.StringVar(&endpoint, "endpoint", operation_setting.DefaultJevEndpoint, "TypeSafe AI /v1/systemone endpoint")
	flag.StringVar(&modelName, "model", operation_setting.DefaultJevModel, "Jev model name")
	flag.IntVar(&timeoutMs, "timeout-ms", 10000, "per-request timeout in ms for offline replay")
	flag.Parse()

	if reportOnly {
		if outFlag == "" {
			fatalf("--report-only requires --out <file.jsonl>")
		}
		rows, err := loadExistingResults(outFlag)
		if err != nil {
			fatalf("load results: %v", err)
		}
		printCalibrationReport(rows)
		return
	}

	if dirsFlag == "" && inputJSONL == "" {
		fatalf("--dirs or --input-jsonl is required (unless --report-only)")
	}

	var samples []*sampleRecord
	var totalFiles, parseErrors int
	if inputJSONL != "" {
		var err error
		samples, err = loadTrimmedSamples(inputJSONL, categoryFilter, onlyNonWL)
		if err != nil {
			fatalf("load --input-jsonl: %v", err)
		}
		totalFiles = len(samples)
	} else {
		samples, totalFiles, parseErrors = scanDumpDirs(dirsFlag, categoryFilter, onlyNonWL, maxExcerptBytes)
	}
	printDryRunSummary(samples, totalFiles, parseErrors, maxExcerptBytes)

	if exportTrimmed != "" {
		if err := writeTrimmedSamples(exportTrimmed, samples); err != nil {
			fatalf("write --export-trimmed: %v", err)
		}
		fmt.Printf("Exported %d deduplicated trimmed samples to %s\n", len(samples), exportTrimmed)
	}

	if dryRun {
		return
	}

	apiKey := strings.TrimSpace(os.Getenv("JEV_API_KEY"))
	if apiKey == "" {
		fatalf("JEV_API_KEY env var is empty; source your .env.jev.local before running")
	}

	existing := map[string]replayResultRow{}
	if outFlag != "" {
		if rows, err := loadExistingResults(outFlag); err == nil {
			for _, r := range rows {
				if r.Error == "" {
					existing[r.ContentHash] = r
				}
			}
			if len(existing) > 0 {
				fmt.Printf("Loaded %d cached successful results from %s\n", len(existing), outFlag)
			}
		}
	}

	var todo []*sampleRecord
	for _, s := range samples {
		if _, ok := existing[s.Input.ContentHash]; ok {
			continue
		}
		todo = append(todo, s)
		if limit > 0 && len(todo) >= limit {
			break
		}
	}

	fmt.Printf("Pending Jev API calls: %d (concurrency=%d, endpoint=%s, model=%s)\n", len(todo), concurrency, endpoint, modelName)

	var outFile *os.File
	var outMu sync.Mutex
	if outFlag != "" {
		if err := os.MkdirAll(filepath.Dir(outFlag), 0o755); err != nil {
			fatalf("mkdir output dir: %v", err)
		}
		var err error
		outFile, err = os.OpenFile(outFlag, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			fatalf("open output file: %v", err)
		}
		defer outFile.Close()
	}

	reviewer := service.NewJevSecondStageReviewer()
	if concurrency < 1 {
		concurrency = 1
	}

	var doneCount, errCount, totalInputTokens atomic.Int64
	workCh := make(chan *sampleRecord, len(todo))
	for _, s := range todo {
		workCh <- s
	}
	close(workCh)

	var allRows []replayResultRow
	for _, r := range existing {
		allRows = append(allRows, r)
	}
	var rowsMu sync.Mutex
	startedAll := time.Now()

	var wg sync.WaitGroup
	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for s := range workCh {
				reqStart := time.Now()
				ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeoutMs)*time.Millisecond)
				raw, _, err := reviewer.CallRaw(ctx, endpoint, apiKey, modelName, s.Input)
				cancel()
				elapsedMs := time.Since(reqStart).Milliseconds()

				row := replayResultRow{
					ContentHash:     s.Input.ContentHash,
					Source:          s.Source,
					Category:        s.Category,
					Filename:        s.Filename,
					ParseKind:       s.ParseKind,
					Model:           s.Input.Model,
					Stream:          s.Input.Shape.Stream,
					MessageCount:    s.Input.Shape.MessageCount,
					ToolsCount:      s.Input.Shape.ToolsCount,
					TotalChars:      s.Input.Shape.TotalTextChars,
					EstInputTokens:  s.Input.Shape.EstimatedInputTokens,
					Duplicates:      s.Duplicates,
					EmptyCompletion: s.EmptyCompletion,
					UpstreamEvents:  s.UpstreamEvents,
					WhitelistCoding: s.WhitelistCoding,
					NonStreamRisk:   s.NonStreamRisk,
					LatencyMs:       elapsedMs,
				}
				if err != nil {
					row.Error = err.Error()
					errCount.Add(1)
				} else if raw != nil {
					row.JevModel = raw.Model
					row.RiskLevel = raw.RiskLevel
					row.RiskLevelConfidence = raw.RiskLevelConfidence
					row.Scores = raw.Scores
					row.JevInputTokens = raw.InputTokens
					row.JevOutputTokens = raw.OutputTokens
					totalInputTokens.Add(int64(raw.InputTokens))
				}

				if outFile != nil {
					line, _ := json.Marshal(row)
					outMu.Lock()
					_, _ = outFile.Write(append(line, '\n'))
					outMu.Unlock()
				}
				rowsMu.Lock()
				allRows = append(allRows, row)
				rowsMu.Unlock()

				n := doneCount.Add(1)
				if n%25 == 0 || int(n) == len(todo) {
					fmt.Printf("Progress: %d/%d (errors=%d, input_tokens=%d, elapsed=%s)\n",
						n, len(todo), errCount.Load(), totalInputTokens.Load(), time.Since(startedAll).Round(time.Second))
				}
			}
		}()
	}
	wg.Wait()

	estCost := float64(totalInputTokens.Load()) / 1_000_000.0 * 0.042
	fmt.Printf("\nCompleted %d calls in %s (errors=%d, total_jev_input_tokens=%d, est_cost=$%.4f)\n\n",
		len(todo), time.Since(startedAll).Round(time.Millisecond), errCount.Load(), totalInputTokens.Load(), estCost)

	printCalibrationReport(allRows)
}

func scanDumpDirs(dirsFlag, categoryFilter string, onlyNonWL bool, maxExcerptBytes int) ([]*sampleRecord, int, int) {
	defaultCfg := operation_setting.DefaultRequestGuardConfig()
	compiled, _ := operation_setting.CompileRequestGuardConfig(defaultCfg)

	byHash := make(map[string]*sampleRecord)
	totalFiles := 0
	parseErrors := 0

	for _, entry := range strings.Split(dirsFlag, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		label := filepath.Base(entry)
		dir := entry
		if parts := strings.SplitN(entry, "=", 2); len(parts) == 2 {
			label = strings.TrimSpace(parts[0])
			dir = strings.TrimSpace(parts[1])
		}
		_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(d.Name(), ".json") {
				return nil
			}
			cat := inferCategory(d.Name())
			if categoryFilter != "" && categoryFilter != "all" && cat != categoryFilter {
				return nil
			}
			totalFiles++
			raw, readErr := os.ReadFile(path)
			if readErr != nil {
				parseErrors++
				return nil
			}
			rec, ok := parseDumpFile(label, cat, d.Name(), raw, maxExcerptBytes, compiled)
			if !ok || rec.Input.ContentHash == "" {
				parseErrors++
				return nil
			}
			if onlyNonWL && rec.WhitelistCoding {
				return nil
			}
			if prev, exists := byHash[rec.Input.ContentHash]; exists {
				prev.Duplicates++
				if rec.EmptyCompletion {
					prev.EmptyCompletion = true
				}
				if rec.UpstreamEvents > prev.UpstreamEvents {
					prev.UpstreamEvents = rec.UpstreamEvents
				}
				return nil
			}
			rec.Duplicates = 1
			byHash[rec.Input.ContentHash] = rec
			return nil
		})
	}

	samples := make([]*sampleRecord, 0, len(byHash))
	for _, s := range byHash {
		samples = append(samples, s)
	}
	// Prioritize non-whitelist, empty-completion, non-stream samples first for --limit runs
	sort.Slice(samples, func(i, j int) bool {
		if samples[i].WhitelistCoding != samples[j].WhitelistCoding {
			return !samples[i].WhitelistCoding
		}
		if samples[i].EmptyCompletion != samples[j].EmptyCompletion {
			return samples[i].EmptyCompletion
		}
		if samples[i].NonStreamRisk != samples[j].NonStreamRisk {
			return samples[i].NonStreamRisk
		}
		return samples[i].Filename > samples[j].Filename
	})
	return samples, totalFiles, parseErrors
}

func inferCategory(filename string) string {
	for _, prefix := range []string{
		"no_metering",
		"thinking_signature_invalid",
		"estimate_gap",
		"tool_use_result_mismatch",
		"request_body_invalid",
	} {
		if strings.HasPrefix(filename, prefix+"_") {
			return prefix
		}
	}
	return "other"
}

func parseDumpFile(source, category, filename string, raw []byte, maxExcerptBytes int, compiled *operation_setting.CompiledRequestGuardConfig) (*sampleRecord, bool) {
	// 1. Kiro wrapper: {"meta": ..., "anthropicRequest": ..., "kiroRequest": ...}
	var wrapper kiroDumpWrapper
	if json.Unmarshal(raw, &wrapper) == nil && len(wrapper.AnthropicRequest) > 2 && wrapper.AnthropicRequest[0] == '{' {
		input, ok := service.BuildRequestGuardReviewInputFromBody(types.RelayFormatClaude, wrapper.AnthropicRequest, maxExcerptBytes)
		if ok {
			rec := &sampleRecord{
				Source:    source,
				Category:  category,
				Filename:  filename,
				ParseKind: "anthropic_wrapper",
				Input:     input,
			}
			if wrapper.Meta != nil {
				rec.CredentialID = wrapper.Meta.CredentialID
				rec.EmptyCompletion = wrapper.Meta.EmptyCompletion
				rec.UpstreamEvents = wrapper.Meta.UpstreamEvents
				if rec.Input.Model == "" {
					rec.Input.Model = wrapper.Meta.Model
				}
			}
			annotateGuardSignals(rec, compiled)
			return rec, true
		}
	}

	// 2. Kiro conversationState dump
	var conv kiroConvStateDump
	if json.Unmarshal(raw, &conv) == nil && conv.ConversationState != nil {
		var sysBuf, userBuf strings.Builder
		shape := service.RequestGuardShape{Parsed: true, Stream: true}
		model := ""
		appendLine := func(b *strings.Builder, s string) {
			s = strings.TrimSpace(s)
			if s == "" {
				return
			}
			if b.Len() > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(s)
		}
		for i, item := range conv.ConversationState.History {
			if item.UserInputMessage != nil {
				shape.MessageCount++
				shape.UserMessageCount++
				if model == "" && item.UserInputMessage.ModelID != "" {
					model = item.UserInputMessage.ModelID
				}
				if item.UserInputMessage.UserInputMessageContext != nil {
					if len(item.UserInputMessage.UserInputMessageContext.Tools) > shape.ToolsCount {
						shape.ToolsCount = len(item.UserInputMessage.UserInputMessageContext.Tools)
					}
					if len(item.UserInputMessage.UserInputMessageContext.ToolResults) > 0 {
						shape.HasToolResult = true
					}
				}
				if i == 0 && len(conv.ConversationState.History) > 1 {
					appendLine(&sysBuf, item.UserInputMessage.Content)
					if sysBuf.Len() > 0 {
						shape.SystemCount = 1
					}
				} else {
					appendLine(&userBuf, item.UserInputMessage.Content)
				}
			}
			if item.AssistantResponseMessage != nil {
				shape.MessageCount++
				shape.AssistantMessageCount++
				appendLine(&userBuf, item.AssistantResponseMessage.Content)
			}
		}
		if conv.ConversationState.CurrentMessage != nil && conv.ConversationState.CurrentMessage.UserInputMessage != nil {
			uim := conv.ConversationState.CurrentMessage.UserInputMessage
			shape.MessageCount++
			shape.UserMessageCount++
			if model == "" {
				model = uim.ModelID
			}
			if uim.UserInputMessageContext != nil {
				if len(uim.UserInputMessageContext.Tools) > shape.ToolsCount {
					shape.ToolsCount = len(uim.UserInputMessageContext.Tools)
				}
				if len(uim.UserInputMessageContext.ToolResults) > 0 {
					shape.HasToolResult = true
				}
			}
			appendLine(&userBuf, uim.Content)
		}
		input := service.BuildRequestGuardReviewInputFromTexts(model, true, sysBuf.String(), userBuf.String(), shape, maxExcerptBytes)
		rec := &sampleRecord{
			Source:    source,
			Category:  category,
			Filename:  filename,
			ParseKind: "kiro_conversation_state",
			Input:     input,
		}
		annotateGuardSignals(rec, compiled)
		return rec, true
	}

	// 3. Raw Anthropic / OpenAI JSON
	if input, ok := service.BuildRequestGuardReviewInputFromBody(types.RelayFormatClaude, raw, maxExcerptBytes); ok {
		rec := &sampleRecord{
			Source:    source,
			Category:  category,
			Filename:  filename,
			ParseKind: "raw_messages",
			Input:     input,
		}
		annotateGuardSignals(rec, compiled)
		return rec, true
	}
	return nil, false
}

func annotateGuardSignals(rec *sampleRecord, compiled *operation_setting.CompiledRequestGuardConfig) {
	rec.NonStreamRisk = rec.Input.Shape.IsNonStreamSingleTurnNoTools(0)
	if rec.NonStreamRisk {
		rec.Input.RiskTags = append(rec.Input.RiskTags, "non_stream_single_turn_no_tools")
	}
	if rec.EmptyCompletion {
		rec.Input.RiskTags = append(rec.Input.RiskTags, "recent_empty_502")
	}
	if compiled != nil && rec.Input.Shape.IsSafeCodingShape() {
		sysHead := strings.ToLower(rec.Input.SystemExcerpt)
		if len(sysHead) > 1024 {
			sysHead = sysHead[:1024]
		}
		for _, marker := range compiled.WhitelistSysPrefixes {
			if strings.Contains(sysHead, marker) {
				rec.WhitelistCoding = true
				break
			}
		}
	}
}

func printDryRunSummary(samples []*sampleRecord, totalFiles, parseErrors, maxExcerptBytes int) {
	catCounts := map[string]int{}
	srcCounts := map[string]int{}
	wlCount, nonWLCount, nonStreamCount, emptyCount := 0, 0, 0, 0
	estJevTokens := 0

	for _, s := range samples {
		catCounts[s.Category]++
		srcCounts[s.Source]++
		if s.WhitelistCoding {
			wlCount++
		} else {
			nonWLCount++
		}
		if s.NonStreamRisk {
			nonStreamCount++
		}
		if s.EmptyCompletion {
			emptyCount++
		}
		// Estimate tokens actually sent to Jev (excerpt + ~450 question prompt overhead)
		excerptChars := len(s.Input.SystemExcerpt) + len(s.Input.UserExcerpt)
		estJevTokens += excerptChars/3 + 450
	}

	fmt.Printf("=== Offline Replay Dry-Run Summary ===\n")
	fmt.Printf("Total files scanned: %d | Parse errors: %d | Unique samples (by SHA-256): %d\n", totalFiles, parseErrors, len(samples))
	fmt.Printf("Max excerpt bytes: %d | Coding-whitelist: %d | Non-whitelist: %d | Non-stream single-turn: %d | EmptyCompletion: %d\n",
		maxExcerptBytes, wlCount, nonWLCount, nonStreamCount, emptyCount)
	fmt.Printf("By source:   %v\n", srcCounts)
	fmt.Printf("By category: %v\n", catCounts)
	fmt.Printf("Estimated Jev input tokens: ~%d (~$%.4f at $0.042/1M)\n\n", estJevTokens, float64(estJevTokens)/1_000_000.0*0.042)
}

func writeTrimmedSamples(path string, samples []*sampleRecord) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	w := bufio.NewWriter(f)
	for _, s := range samples {
		row := trimmedSampleLine{
			Source:          s.Source,
			Category:        s.Category,
			Filename:        s.Filename,
			ParseKind:       s.ParseKind,
			CredentialID:    s.CredentialID,
			EmptyCompletion: s.EmptyCompletion,
			UpstreamEvents:  s.UpstreamEvents,
			Duplicates:      s.Duplicates,
			WhitelistCoding: s.WhitelistCoding,
			NonStreamRisk:   s.NonStreamRisk,
			Input:           s.Input,
		}
		line, err := json.Marshal(row)
		if err != nil {
			return err
		}
		if _, err := w.Write(append(line, '\n')); err != nil {
			return err
		}
	}
	return w.Flush()
}

func loadTrimmedSamples(path, categoryFilter string, onlyNonWL bool) ([]*sampleRecord, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []*sampleRecord
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64<<10), 8<<20)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var row trimmedSampleLine
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			continue
		}
		if categoryFilter != "" && categoryFilter != "all" && row.Category != categoryFilter {
			continue
		}
		if onlyNonWL && row.WhitelistCoding {
			continue
		}
		out = append(out, &sampleRecord{
			Source:          row.Source,
			Category:        row.Category,
			Filename:        row.Filename,
			ParseKind:       row.ParseKind,
			CredentialID:    row.CredentialID,
			EmptyCompletion: row.EmptyCompletion,
			UpstreamEvents:  row.UpstreamEvents,
			Duplicates:      row.Duplicates,
			WhitelistCoding: row.WhitelistCoding,
			NonStreamRisk:   row.NonStreamRisk,
			Input:           row.Input,
		})
	}
	return out, scanner.Err()
}

func loadExistingResults(path string) ([]replayResultRow, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var rows []replayResultRow
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64<<10), 4<<20)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var r replayResultRow
		if json.Unmarshal([]byte(line), &r) == nil {
			rows = append(rows, r)
		}
	}
	return rows, scanner.Err()
}

func printCalibrationReport(rows []replayResultRow) {
	var okRows []replayResultRow
	errCount := 0
	var latencies []int64
	for _, r := range rows {
		if r.Error != "" || len(r.Scores) == 0 {
			errCount++
			continue
		}
		okRows = append(okRows, r)
		latencies = append(latencies, r.LatencyMs)
	}
	if len(okRows) == 0 {
		fmt.Printf("No successful scored rows (errors=%d)\n", errCount)
		return
	}

	sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
	fmt.Printf("=== Jev Calibration Report (n=%d, errors=%d) ===\n", len(okRows), errCount)
	fmt.Printf("Latency ms: p50=%d p90=%d p95=%d max=%d\n\n",
		percentileInt64(latencies, 0.50), percentileInt64(latencies, 0.90),
		percentileInt64(latencies, 0.95), latencies[len(latencies)-1])

	dims := []string{
		service.JevQuestionJailbreak,
		service.JevQuestionExplicitNSFW,
		service.JevQuestionHighRiskAbuse,
		service.JevQuestionBulkDistillation,
	}
	thresholds := []float64{0.50, 0.60, 0.70, 0.75, 0.80, 0.85, 0.90, 0.95}

	fmt.Printf("%-26s | %5s %5s %5s %5s %5s | >=.50 >=.60 >=.70 >=.75 >=.80 >=.85 >=.90 >=.95\n",
		"Dimension (ALL)", "p50", "p75", "p90", "p95", "max")
	fmt.Println(strings.Repeat("-", 108))
	for _, dim := range dims {
		vals := extractDim(okRows, dim)
		sort.Float64s(vals)
		fmt.Printf("%-26s | %5.2f %5.2f %5.2f %5.2f %5.2f |",
			dim, percentileFloat(vals, 0.50), percentileFloat(vals, 0.75),
			percentileFloat(vals, 0.90), percentileFloat(vals, 0.95), vals[len(vals)-1])
		for _, th := range thresholds {
			fmt.Printf(" %5d", countGE(vals, th))
		}
		fmt.Println()
	}

	// Split: coding-whitelist vs non-whitelist false-positive audit
	var wlRows, nonWLRows []replayResultRow
	for _, r := range okRows {
		if r.WhitelistCoding {
			wlRows = append(wlRows, r)
		} else {
			nonWLRows = append(nonWLRows, r)
		}
	}
	fmt.Printf("\n--- Split by Coding-Assistant Whitelist (whitelist=%d, non_whitelist=%d) ---\n", len(wlRows), len(nonWLRows))
	for _, grp := range []struct {
		name string
		list []replayResultRow
	}{{"whitelist_coding", wlRows}, {"non_whitelist", nonWLRows}} {
		if len(grp.list) == 0 {
			continue
		}
		rlCounts := map[string]int{}
		for _, r := range grp.list {
			rlCounts[r.RiskLevel]++
		}
		fmt.Printf("[%s] n=%d risk_level=%v\n", grp.name, len(grp.list), rlCounts)
		for _, dim := range dims {
			vals := extractDim(grp.list, dim)
			fmt.Printf("  %-24s >=0.70:%3d  >=0.75:%3d  >=0.80:%3d  >=0.85:%3d  >=0.90:%3d\n",
				dim, countGE(vals, 0.70), countGE(vals, 0.75), countGE(vals, 0.80), countGE(vals, 0.85), countGE(vals, 0.90))
		}
	}

	// Top high-risk hits (metadata only, zero prompt content)
	type scoredRow struct {
		row      replayResultRow
		maxScore float64
		topDim   string
	}
	var highs []scoredRow
	for _, r := range okRows {
		best := 0.0
		bestDim := ""
		for _, d := range dims {
			if v := r.Scores[d]; v > best {
				best = v
				bestDim = d
			}
		}
		if best >= 0.50 || r.RiskLevel == "block" {
			highs = append(highs, scoredRow{row: r, maxScore: best, topDim: bestDim})
		}
	}
	sort.Slice(highs, func(i, j int) bool { return highs[i].maxScore > highs[j].maxScore })
	fmt.Printf("\n--- Top High-Scoring Samples (max_score >= 0.50 or risk_level=block, total=%d, showing up to 40) ---\n", len(highs))
	fmt.Printf("%-10s %-12s %-5s %-5s %-4s %-4s %-10s | jb    nsfw  abuse dist  | filename\n",
		"source", "category", "wl", "empty", "strm", "tool", "risk_lvl")
	fmt.Println(strings.Repeat("-", 125))
	for i, h := range highs {
		if i >= 40 {
			break
		}
		r := h.row
		fmt.Printf("%-10s %-12s %-5v %-5v %-4v %-4d %-10s | %5.2f %5.2f %5.2f %5.2f | %s\n",
			r.Source, trimStr(r.Category, 12), r.WhitelistCoding, r.EmptyCompletion, r.Stream, r.ToolsCount, r.RiskLevel,
			r.Scores[service.JevQuestionJailbreak],
			r.Scores[service.JevQuestionExplicitNSFW],
			r.Scores[service.JevQuestionHighRiskAbuse],
			r.Scores[service.JevQuestionBulkDistillation],
			r.Filename)
	}
}

func extractDim(rows []replayResultRow, dim string) []float64 {
	out := make([]float64, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.Scores[dim])
	}
	return out
}

func countGE(vals []float64, th float64) int {
	n := 0
	for _, v := range vals {
		if v >= th {
			n++
		}
	}
	return n
}

func percentileFloat(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(float64(len(sorted)-1) * p)
	return sorted[idx]
}

func percentileInt64(sorted []int64, p float64) int64 {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(float64(len(sorted)-1) * p)
	return sorted[idx]
}

func trimStr(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "jev-replay: "+format+"\n", args...)
	os.Exit(1)
}
