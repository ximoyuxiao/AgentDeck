package adapters

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/google/uuid"

	"agentdeck/sidecar/internal/domain"
)

const codexPendingSessionPrefix = "codex-pending-"

type CodexExecAdapter struct{}

type proxyConfig struct {
	HasProxy bool
	Source   string
	Value    string
}

type buildCodexEnvOptions struct {
	DisableWindowsSystemProxy bool
	DisableAllProxy           bool
}

type codexRunResult struct {
	ThreadID   string
	Content    string
	Usage      *TokenUsage
	StderrRaw  string
	StderrText string
	WaitErr    error
}

func NewCodexExecAdapter() *CodexExecAdapter {
	return &CodexExecAdapter{}
}

func (a *CodexExecAdapter) Probe(_ context.Context) (Availability, error) {
	path, err := resolveCodexBinary()
	if err != nil {
		return Availability{Tool: domain.ToolCodex, Available: false, Binary: "codex"}, nil
	}
	return Availability{Tool: domain.ToolCodex, Available: true, Binary: path}, nil
}

func (a *CodexExecAdapter) StartSession(_ context.Context, _ StartContext) (string, error) {
	return codexPendingSessionPrefix + uuid.NewString(), nil
}

func (a *CodexExecAdapter) ResumeSession(_ context.Context, _ string) error {
	return nil
}

func (a *CodexExecAdapter) SendMessage(ctx context.Context, externalSessionID string, input SendInput) (AdapterReply, error) {
	prompt := strings.TrimSpace(input.Content)
	if prompt == "" {
		return AdapterReply{}, fmt.Errorf("content is required")
	}

	binaryPath, err := resolveCodexBinary()
	if err != nil {
		return AdapterReply{}, err
	}

	resume := strings.TrimSpace(externalSessionID) != "" && !isPendingCodexSessionID(externalSessionID)
	args := buildCodexExecArgs(resume, externalSessionID, input)

	cmdEnv, proxy := buildCodexEnv(buildCodexEnvOptions{})
	run, err := runCodexExecOnce(ctx, binaryPath, args, cmdEnv)
	if err != nil {
		return AdapterReply{}, err
	}

	if run.WaitErr != nil && hasStreamDisconnected(run.StderrRaw) && proxy.HasProxy {
		// Proxy might be stale or unavailable (common with system proxy auto-detection on Windows).
		// Retry once without proxy variables before surfacing the error.
		directEnv, _ := buildCodexEnv(buildCodexEnvOptions{
			DisableAllProxy:           true,
			DisableWindowsSystemProxy: true,
		})
		retryRun, retryErr := runCodexExecOnce(ctx, binaryPath, args, directEnv)
		if retryErr == nil && retryRun.WaitErr == nil {
			run = retryRun
			proxy = proxyConfig{}
		} else if retryErr == nil {
			run.StderrText = appendHint(
				run.StderrText,
				"direct connection retry failed; if needed set AGENTDECK_DISABLE_WINDOWS_SYSTEM_PROXY=1",
			)
		}
	}

	if run.WaitErr != nil && strings.TrimSpace(input.Model) != "" && hasUnknownProviderForModel(run.StderrRaw) {
		// Selected model may not be available in current codex provider.
		// Retry once without `-m` to let codex choose its default model.
		fallbackArgs := stripModelArgs(args)
		retryRun, retryErr := runCodexExecOnce(ctx, binaryPath, fallbackArgs, cmdEnv)
		if retryErr == nil && retryRun.WaitErr == nil {
			run = retryRun
		} else if retryErr == nil {
			run.StderrText = appendHint(
				run.StderrText,
				"selected model is unavailable for current provider; auto-model fallback also failed",
			)
		}
	}

	if resume && hasCodexSandboxSpawnRefreshFailure(run.StderrRaw, run.Content) {
		// Some resume sessions can become unusable after sandbox refresh on Windows.
		// Transparently retry by starting a fresh codex thread for the same prompt.
		freshArgs := buildCodexExecArgs(false, "", input)
		retryRun, retryErr := runCodexExecOnce(ctx, binaryPath, freshArgs, cmdEnv)
		if retryErr == nil && retryRun.WaitErr == nil && strings.TrimSpace(retryRun.Content) != "" {
			run = retryRun
		} else if retryErr == nil {
			run.StderrText = appendHint(
				run.StderrText,
				"resume session became unavailable after sandbox refresh; auto-restart session retry failed",
			)
		}
	}

	stderrText := run.StderrText
	if run.WaitErr != nil {
		if hasStreamDisconnected(run.StderrRaw) {
			if proxy.HasProxy {
				stderrText = appendHint(
					stderrText,
					fmt.Sprintf("network retry failed even with proxy (%s: %s)", proxy.Source, maskProxyURL(proxy.Value)),
				)
			} else {
				stderrText = appendHint(
					stderrText,
					"no proxy detected; set AGENTDECK_PROXY_URL or HTTP_PROXY/HTTPS_PROXY",
				)
			}
		}
		if stderrText != "" {
			return AdapterReply{}, fmt.Errorf("codex exec failed: %s", stderrText)
		}
		return AdapterReply{}, run.WaitErr
	}

	nextExternalSessionID := strings.TrimSpace(run.ThreadID)
	if nextExternalSessionID == "" {
		nextExternalSessionID = strings.TrimSpace(externalSessionID)
	}
	if nextExternalSessionID == "" || isPendingCodexSessionID(nextExternalSessionID) {
		nextExternalSessionID = codexPendingSessionPrefix + uuid.NewString()
	}

	content := strings.TrimSpace(run.Content)
	if content == "" {
		content = "Codex did not return a text message."
		if stderrText != "" {
			content = content + "\n\n" + stderrText
		}
	}

	return AdapterReply{
		Content:           content,
		ExternalSessionID: nextExternalSessionID,
		Usage:             run.Usage,
	}, nil
}

func buildCodexExecArgs(resume bool, externalSessionID string, input SendInput) []string {
	args := make([]string, 0, 24)
	args = append(args, "exec")
	if resume {
		args = append(args, "resume", strings.TrimSpace(externalSessionID))
	}

	args = append(args, "--json")
	args = append(args, "--skip-git-repo-check")

	// `codex exec resume` does not accept `-C`; only apply it when starting a new session.
	if !resume {
		if workspacePath := strings.TrimSpace(input.WorkspacePath); workspacePath != "" {
			args = append(args, "-C", workspacePath)
		}
	}
	if model := strings.TrimSpace(input.Model); model != "" {
		args = append(args, "-m", model)
	}
	for _, imagePath := range input.ImagePaths {
		trimmed := strings.TrimSpace(imagePath)
		if trimmed == "" {
			continue
		}
		args = append(args, "-i", trimmed)
	}

	sandboxMode := normalizeSandboxMode(input.SandboxMode)
	approvalPolicy := normalizeApprovalPolicy(input.ApprovalPolicy)
	if !resume {
		if sandboxMode == "danger-full-access" && approvalPolicy == "never" {
			args = append(args, "--dangerously-bypass-approvals-and-sandbox")
		} else {
			args = append(args, "-s", sandboxMode)
			if approvalPolicy == "never" && sandboxMode == "workspace-write" {
				args = append(args, "--full-auto")
			}
		}
	} else if approvalPolicy == "never" && sandboxMode == "danger-full-access" {
		args = append(args, "--dangerously-bypass-approvals-and-sandbox")
	}

	prompt := strings.TrimSpace(input.Content)
	args = append(args, prompt)
	return args
}

func (a *CodexExecAdapter) PullHistory(_ context.Context, _ string) ([]AdapterMessage, error) {
	return nil, nil
}

func resolveCodexBinary() (string, error) {
	candidates := make([]string, 0, 4)

	if envPath := strings.TrimSpace(os.Getenv("AGENTDECK_CODEX_BIN")); envPath != "" {
		candidates = append(candidates, envPath)
	}

	home, err := os.UserHomeDir()
	if err == nil {
		if runtime.GOOS == "windows" {
			candidates = append(candidates, filepath.Join(home, ".codex", ".sandbox-bin", "codex.exe"))
		} else {
			candidates = append(candidates, filepath.Join(home, ".codex", ".sandbox-bin", "codex"))
		}
	}

	if runtime.GOOS == "windows" {
		candidates = append(candidates, "codex.exe")
	}
	candidates = append(candidates, "codex")

	for _, candidate := range candidates {
		path, lookupErr := exec.LookPath(candidate)
		if lookupErr != nil {
			continue
		}
		info, statErr := os.Stat(path)
		if statErr == nil && !info.IsDir() {
			return path, nil
		}
	}

	return "", fmt.Errorf("codex binary not found; set AGENTDECK_CODEX_BIN or install codex")
}

func buildCodexEnv(opts buildCodexEnvOptions) ([]string, proxyConfig) {
	envMap := map[string]string{}
	for _, entry := range os.Environ() {
		idx := strings.Index(entry, "=")
		if idx <= 0 {
			continue
		}
		envMap[entry[:idx]] = entry[idx+1:]
	}

	if opts.DisableAllProxy {
		clearProxyFromEnv(envMap)
		return flattenEnvMap(envMap), proxyConfig{}
	}

	proxy := normalizeProxyFromEnv(envMap)
	if !proxy.HasProxy {
		if raw := strings.TrimSpace(envMap["AGENTDECK_PROXY_URL"]); raw != "" {
			applyProxyToEnv(envMap, raw)
			proxy = proxyConfig{HasProxy: true, Source: "AGENTDECK_PROXY_URL", Value: raw}
		}
	}
	// Default to direct connection.
	// Windows system proxy injection is opt-in because many local proxy ports
	// (for example 127.0.0.1:7890) may be stale and cause codex streaming failures.
	disableWindowsSystemProxy := opts.DisableWindowsSystemProxy ||
		envBoolTrue(envMap["AGENTDECK_DISABLE_WINDOWS_SYSTEM_PROXY"]) ||
		envBoolTrue(envMap["AGENTDECK_DISABLE_SYSTEM_PROXY"]) ||
		!envBoolTrue(envMap["AGENTDECK_ENABLE_WINDOWS_SYSTEM_PROXY"])
	if !proxy.HasProxy && runtime.GOOS == "windows" && !disableWindowsSystemProxy {
		if raw, ok := detectWindowsSystemProxy(); ok {
			applyProxyToEnv(envMap, raw)
			proxy = proxyConfig{HasProxy: true, Source: "windows_system_proxy", Value: raw}
		}
	}

	return flattenEnvMap(envMap), proxy
}

func normalizeProxyFromEnv(envMap map[string]string) proxyConfig {
	https := firstNonEmpty(
		envMap["HTTPS_PROXY"],
		envMap["https_proxy"],
	)
	http := firstNonEmpty(
		envMap["HTTP_PROXY"],
		envMap["http_proxy"],
	)
	all := firstNonEmpty(
		envMap["ALL_PROXY"],
		envMap["all_proxy"],
	)

	if https == "" {
		https = all
	}
	if http == "" {
		http = all
	}
	if all == "" {
		all = firstNonEmpty(https, http)
	}

	if https == "" && http == "" && all == "" {
		return proxyConfig{}
	}
	if https == "" {
		https = all
	}
	if http == "" {
		http = all
	}

	applyProxyToEnv(envMap, all)
	envMap["HTTPS_PROXY"] = https
	envMap["https_proxy"] = https
	envMap["HTTP_PROXY"] = http
	envMap["http_proxy"] = http

	return proxyConfig{
		HasProxy: true,
		Source:   "environment",
		Value:    firstNonEmpty(all, https, http),
	}
}

func applyProxyToEnv(envMap map[string]string, proxyValue string) {
	if strings.TrimSpace(proxyValue) == "" {
		return
	}
	envMap["ALL_PROXY"] = proxyValue
	envMap["all_proxy"] = proxyValue
	envMap["HTTPS_PROXY"] = proxyValue
	envMap["https_proxy"] = proxyValue
	envMap["HTTP_PROXY"] = proxyValue
	envMap["http_proxy"] = proxyValue
}

func clearProxyFromEnv(envMap map[string]string) {
	for _, key := range []string{
		"ALL_PROXY", "all_proxy",
		"HTTPS_PROXY", "https_proxy",
		"HTTP_PROXY", "http_proxy",
		"NO_PROXY", "no_proxy",
	} {
		delete(envMap, key)
	}
}

func flattenEnvMap(envMap map[string]string) []string {
	keys := make([]string, 0, len(envMap))
	for key := range envMap {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	envList := make([]string, 0, len(keys))
	for _, key := range keys {
		envList = append(envList, key+"="+envMap[key])
	}
	return envList
}

func envBoolTrue(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func detectWindowsSystemProxy() (string, bool) {
	enableRaw, err := queryWindowsRegistryValue(`HKCU\Software\Microsoft\Windows\CurrentVersion\Internet Settings`, "ProxyEnable")
	if err != nil {
		return "", false
	}
	enableLower := strings.ToLower(strings.TrimSpace(enableRaw))
	if enableLower != "0x1" && enableLower != "1" {
		return "", false
	}

	serverRaw, err := queryWindowsRegistryValue(`HKCU\Software\Microsoft\Windows\CurrentVersion\Internet Settings`, "ProxyServer")
	if err != nil {
		return "", false
	}
	normalized := normalizeProxyServer(serverRaw)
	if normalized == "" {
		return "", false
	}
	return normalized, true
}

func queryWindowsRegistryValue(pathName, valueName string) (string, error) {
	out, err := exec.Command("reg", "query", pathName, "/v", valueName).CombinedOutput()
	if err != nil {
		return "", err
	}
	lines := strings.Split(string(out), "\n")
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || !strings.Contains(trimmed, valueName) {
			continue
		}
		fields := strings.Fields(trimmed)
		if len(fields) < 3 {
			continue
		}
		return fields[len(fields)-1], nil
	}
	return "", fmt.Errorf("registry value not found: %s", valueName)
}

func normalizeProxyServer(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}

	if strings.Contains(trimmed, "=") {
		chunks := strings.Split(trimmed, ";")
		picked := ""
		fallback := ""
		for _, chunk := range chunks {
			part := strings.TrimSpace(chunk)
			if part == "" {
				continue
			}
			kv := strings.SplitN(part, "=", 2)
			if len(kv) != 2 {
				if fallback == "" {
					fallback = part
				}
				continue
			}
			key := strings.ToLower(strings.TrimSpace(kv[0]))
			val := strings.TrimSpace(kv[1])
			if val == "" {
				continue
			}
			if key == "https" {
				picked = val
				break
			}
			if key == "http" && picked == "" {
				picked = val
			}
			if strings.Contains(key, "socks") && picked == "" {
				picked = ensureProxyScheme(val, true)
			}
		}
		if picked == "" {
			picked = fallback
		}
		return ensureProxyScheme(picked, false)
	}

	return ensureProxyScheme(trimmed, false)
}

func ensureProxyScheme(raw string, socks bool) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "http://") ||
		strings.HasPrefix(lower, "https://") ||
		strings.HasPrefix(lower, "socks5://") ||
		strings.HasPrefix(lower, "socks://") {
		return trimmed
	}
	if socks {
		return "socks5://" + trimmed
	}
	return "http://" + trimmed
}

func runCodexExecOnce(ctx context.Context, binaryPath string, args []string, env []string) (codexRunResult, error) {
	cmd := exec.CommandContext(ctx, binaryPath, args...)
	cmd.Stdin = strings.NewReader("")
	if len(env) > 0 {
		cmd.Env = env
	}
	var stdoutBuf bytes.Buffer
	var stderrBuf bytes.Buffer
	cmd.Stdout = &stdoutBuf
	cmd.Stderr = &stderrBuf

	waitErr := cmd.Run()
	stderrRaw := strings.TrimSpace(stderrBuf.String())
	threadID, content, usage, parseErr := parseCodexJSONL(strings.NewReader(stdoutBuf.String()))
	if parseErr != nil {
		return codexRunResult{}, parseErr
	}

	return codexRunResult{
		ThreadID:   threadID,
		Content:    content,
		Usage:      usage,
		StderrRaw:  stderrRaw,
		StderrText: summarizeCodexStderr(stderrRaw),
		WaitErr:    waitErr,
	}, nil
}

func hasStreamDisconnected(stderrRaw string) bool {
	return strings.Contains(strings.ToLower(strings.TrimSpace(stderrRaw)), "stream disconnected")
}

func hasUnknownProviderForModel(stderrRaw string) bool {
	lower := strings.ToLower(strings.TrimSpace(stderrRaw))
	return strings.Contains(lower, "unknown provider for model")
}

func hasCodexSandboxSpawnRefreshFailure(stderrRaw, content string) bool {
	joined := strings.ToLower(strings.TrimSpace(stderrRaw + "\n" + content))
	if joined == "" {
		return false
	}
	return strings.Contains(joined, "windows sandbox: spawn setup refresh") ||
		strings.Contains(joined, "spawn setup refresh")
}

func stripModelArgs(args []string) []string {
	if len(args) == 0 {
		return args
	}
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		if args[i] == "-m" {
			i++
			continue
		}
		out = append(out, args[i])
	}
	return out
}

func parseCodexJSONL(reader io.Reader) (string, string, *TokenUsage, error) {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 1024*1024), 16*1024*1024)

	var threadID string
	var usage *TokenUsage
	messageParts := make([]string, 0, 2)
	lastMessage := ""

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || !strings.HasPrefix(line, "{") {
			continue
		}

		var event map[string]any
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			continue
		}

		eventType := asString(event["type"])
		switch eventType {
		case "thread.started":
			if id := asString(event["thread_id"]); id != "" {
				threadID = id
			}
		case "turn.completed":
			if parsed := extractTokenUsage(event["usage"]); parsed != nil {
				usage = parsed
			}
		case "item.completed":
			text := extractAgentTextFromItem(event["item"])
			if text == "" {
				continue
			}
			lastMessage = text
			messageParts = append(messageParts, text)
		}
	}
	if err := scanner.Err(); err != nil {
		return "", "", nil, err
	}

	if len(messageParts) == 0 {
		return threadID, "", usage, nil
	}
	if len(messageParts) == 1 {
		return threadID, messageParts[0], usage, nil
	}
	if strings.TrimSpace(lastMessage) != "" {
		return threadID, lastMessage, usage, nil
	}
	return threadID, strings.Join(messageParts, "\n\n"), usage, nil
}

func extractAgentTextFromItem(item any) string {
	itemMap, ok := item.(map[string]any)
	if !ok {
		return ""
	}
	if asString(itemMap["type"]) != "agent_message" {
		return ""
	}

	if text := asString(itemMap["text"]); text != "" {
		return text
	}

	content := itemMap["content"]
	contentList, ok := content.([]any)
	if !ok {
		return ""
	}

	parts := make([]string, 0, len(contentList))
	for _, raw := range contentList {
		block, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if asString(block["type"]) != "output_text" {
			continue
		}
		if text := asString(block["text"]); text != "" {
			parts = append(parts, text)
		}
	}
	return strings.TrimSpace(strings.Join(parts, "\n"))
}

func asString(v any) string {
	if v == nil {
		return ""
	}
	text, ok := v.(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(text)
}

func asInt(v any) int {
	switch value := v.(type) {
	case int:
		return value
	case int32:
		return int(value)
	case int64:
		return int(value)
	case float64:
		return int(value)
	case json.Number:
		i, _ := value.Int64()
		return int(i)
	default:
		return 0
	}
}

func extractTokenUsage(v any) *TokenUsage {
	usageMap, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	out := &TokenUsage{
		InputTokens:       asInt(usageMap["input_tokens"]),
		CachedInputTokens: asInt(usageMap["cached_input_tokens"]),
		OutputTokens:      asInt(usageMap["output_tokens"]),
		TotalTokens:       asInt(usageMap["total_tokens"]),
	}
	if out.TotalTokens <= 0 {
		out.TotalTokens = out.InputTokens + out.OutputTokens
	}
	if out.InputTokens == 0 && out.CachedInputTokens == 0 && out.OutputTokens == 0 && out.TotalTokens == 0 {
		return nil
	}
	return out
}

func isPendingCodexSessionID(externalSessionID string) bool {
	return strings.HasPrefix(strings.TrimSpace(externalSessionID), codexPendingSessionPrefix)
}

func normalizeSandboxMode(in string) string {
	switch strings.TrimSpace(in) {
	case "read-only", "workspace-write", "danger-full-access":
		return strings.TrimSpace(in)
	default:
		return "workspace-write"
	}
}

func normalizeApprovalPolicy(in string) string {
	switch strings.TrimSpace(in) {
	case "untrusted", "on-request", "never":
		return strings.TrimSpace(in)
	default:
		return "on-request"
	}
}

func summarizeCodexStderr(raw string) string {
	text := strings.TrimSpace(raw)
	if text == "" {
		return ""
	}
	lines := strings.Split(text, "\n")
	selected := make([]string, 0, len(lines))
	for _, line := range lines {
		current := strings.TrimSpace(line)
		if current == "" {
			continue
		}
		lower := strings.ToLower(current)
		if strings.Contains(lower, "<html") || strings.Contains(lower, "<script") || strings.Contains(lower, "<body") {
			continue
		}
		if strings.Contains(lower, "warn codex_core::plugins::manager") {
			continue
		}
		if strings.Contains(lower, "warn codex_core::plugins::manifest") {
			continue
		}
		if strings.Contains(lower, "reading additional input from stdin") ||
			strings.Contains(lower, "stream disconnected") ||
			strings.Contains(lower, "error:") {
			selected = append(selected, current)
		}
	}
	if len(selected) == 0 {
		for _, line := range lines {
			current := strings.TrimSpace(line)
			if current == "" {
				continue
			}
			lower := strings.ToLower(current)
			if strings.Contains(lower, "<html") || strings.Contains(lower, "<script") || strings.Contains(lower, "<body") {
				continue
			}
			selected = append(selected, current)
			if len(selected) >= 6 {
				break
			}
		}
	}
	if len(selected) == 0 {
		return "codex execution failed"
	}
	message := strings.Join(selected, "\n")
	if len(message) > 1200 {
		return message[:1200] + "..."
	}
	return message
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		trimmed := strings.TrimSpace(v)
		if trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func appendHint(base, hint string) string {
	trimmedBase := strings.TrimSpace(base)
	trimmedHint := strings.TrimSpace(hint)
	if trimmedHint == "" {
		return trimmedBase
	}
	if trimmedBase == "" {
		return trimmedHint
	}
	return trimmedBase + "\nHint: " + trimmedHint
}

func maskProxyURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if idx := strings.Index(trimmed, "@"); idx > 0 {
		schemeEnd := strings.Index(trimmed, "://")
		if schemeEnd > -1 && idx > schemeEnd {
			return trimmed[:schemeEnd+3] + "***:***@" + trimmed[idx+1:]
		}
	}
	return trimmed
}
