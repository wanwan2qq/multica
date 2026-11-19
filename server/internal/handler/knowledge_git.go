package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

var knowledgeHTTPClient = &http.Client{Timeout: 20 * time.Second}

// Downloads move a whole blob rather than a preview-sized slice, so they get a
// budget a large file on a slow link can still finish inside. The preview
// client's 20s is tuned for the 256 KiB reads it actually performs.
var knowledgeDownloadHTTPClient = &http.Client{Timeout: 5 * time.Minute}

var errKnowledgeFileNotFound = errors.New("knowledge file not found")

// knowledgeGitTokenSettingsKey is the workspace-settings field that holds a
// workspace-wide Git credential for knowledge browse. It is write-only: API
// and daemon payloads strip it and report only whether one is set.
const knowledgeGitTokenSettingsKey = "knowledge_git_token"

// knowledgeGitTokensSettingsKey holds per-repository credentials, keyed by the
// exact repository URL in the workspace repo list. Write-only for the same
// reason as the workspace-wide token, and it wins over it for its repository.
const knowledgeGitTokensSettingsKey = "knowledge_git_tokens"

type knowledgeTokenCtxKey struct{}

func withKnowledgeToken(ctx context.Context, token string) context.Context {
	token = strings.TrimSpace(token)
	if token == "" {
		return ctx
	}
	return context.WithValue(ctx, knowledgeTokenCtxKey{}, token)
}

func knowledgeTokenFromContext(ctx context.Context) string {
	token, _ := ctx.Value(knowledgeTokenCtxKey{}).(string)
	return strings.TrimSpace(token)
}

func knowledgeGitTokenFromSettings(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	var settings map[string]any
	if err := json.Unmarshal(raw, &settings); err != nil {
		return ""
	}
	token, _ := settings[knowledgeGitTokenSettingsKey].(string)
	return strings.TrimSpace(token)
}

// knowledgeGitTokensFromSettings reads the per-repository credentials. Entries
// without a URL or a token are dropped so an empty string in a payload cannot
// masquerade as a stored credential.
func knowledgeGitTokensFromSettings(raw []byte) map[string]string {
	if len(raw) == 0 {
		return nil
	}
	var settings struct {
		Tokens map[string]string `json:"knowledge_git_tokens"`
	}
	if err := json.Unmarshal(raw, &settings); err != nil {
		return nil
	}
	out := make(map[string]string, len(settings.Tokens))
	for repoURL, token := range settings.Tokens {
		repoURL = strings.TrimSpace(repoURL)
		token = strings.TrimSpace(token)
		if repoURL == "" || token == "" {
			continue
		}
		out[repoURL] = token
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// knowledgeTokenForRepo resolves the credential for one selected repository:
// its own token first, then the workspace-wide one (which callers let fall
// through to KNOWLEDGE_GIT_TOKEN).
func knowledgeTokenForRepo(repoURL string, repoTokens map[string]string, fallback string) string {
	if token := strings.TrimSpace(repoTokens[repoURL]); token != "" {
		return token
	}
	return fallback
}

// redactKnowledgeGitTokenJSON removes the credentials before settings leave
// the process. Non-object settings are returned unchanged.
func redactKnowledgeGitTokenJSON(raw []byte) []byte {
	if len(raw) == 0 {
		return raw
	}
	var settings map[string]any
	if err := json.Unmarshal(raw, &settings); err != nil {
		return raw
	}
	_, hasToken := settings[knowledgeGitTokenSettingsKey]
	_, hasTokens := settings[knowledgeGitTokensSettingsKey]
	if !hasToken && !hasTokens {
		return raw
	}
	delete(settings, knowledgeGitTokenSettingsKey)
	delete(settings, knowledgeGitTokensSettingsKey)
	out, err := json.Marshal(settings)
	if err != nil {
		return raw
	}
	return out
}

type gitRemote struct {
	Host     string
	Owner    string
	Repo     string
	Provider string
}

func (r gitRemote) projectPath() string {
	if r.Owner == "" {
		return r.Repo
	}
	return r.Owner + "/" + r.Repo
}

func parseGitRemote(raw string) (gitRemote, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return gitRemote{}, fmt.Errorf("repository URL is empty")
	}
	var host, repoPath string
	if strings.HasPrefix(raw, "git@") {
		rest := strings.TrimPrefix(raw, "git@")
		var ok bool
		host, repoPath, ok = strings.Cut(rest, ":")
		if !ok {
			return gitRemote{}, fmt.Errorf("invalid git SSH URL")
		}
	} else {
		if !strings.Contains(raw, "://") {
			raw = "https://" + raw
		}
		parsed, err := url.Parse(raw)
		if err != nil {
			return gitRemote{}, fmt.Errorf("invalid repository URL: %w", err)
		}
		host = parsed.Hostname()
		repoPath = strings.Trim(parsed.Path, "/")
	}
	parts := make([]string, 0, 4)
	for _, part := range strings.Split(repoPath, "/") {
		if part == "" || part == ".git" {
			continue
		}
		parts = append(parts, part)
	}
	if len(parts) < 2 {
		return gitRemote{}, fmt.Errorf("expected owner/repo in %s", raw)
	}
	repo := strings.TrimSuffix(parts[len(parts)-1], ".git")
	owner := strings.Join(parts[:len(parts)-1], "/")
	provider := "gitea"
	if host == "github.com" || host == "www.github.com" {
		if len(parts) != 2 {
			return gitRemote{}, fmt.Errorf("expected owner/repo in %s", raw)
		}
		provider = "github"
		host = "github.com"
	} else if len(parts) >= 3 || strings.EqualFold(strings.TrimSpace(os.Getenv("KNOWLEDGE_GIT_PROVIDER")), "gitlab") {
		provider = "gitlab"
	}
	return gitRemote{
		Host:     host,
		Owner:    owner,
		Repo:     repo,
		Provider: provider,
	}, nil
}

func escapeRepoPath(p string) string {
	parts := strings.Split(strings.TrimPrefix(p, "/"), "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	return strings.Join(parts, "/")
}

func (r gitRemote) browseFile(ref, filePath string) string {
	ref = strings.TrimPrefix(ref, "/")
	filePath = strings.TrimPrefix(filePath, "/")
	if r.Provider == "github" {
		if filePath == "" {
			return fmt.Sprintf("https://github.com/%s/%s/tree/%s", r.Owner, r.Repo, ref)
		}
		return fmt.Sprintf("https://github.com/%s/%s/blob/%s/%s", r.Owner, r.Repo, ref, filePath)
	}
	base := fmt.Sprintf("https://%s/%s", r.Host, r.projectPath())
	if r.Provider == "gitlab" {
		if filePath == "" {
			return fmt.Sprintf("%s/-/tree/%s", base, ref)
		}
		return fmt.Sprintf("%s/-/blob/%s/%s", base, ref, filePath)
	}
	if filePath == "" {
		return fmt.Sprintf("%s/src/branch/%s", base, ref)
	}
	return fmt.Sprintf("%s/src/branch/%s/%s", base, ref, filePath)
}

func resolveDefaultRefHTTP(ctx context.Context, remote gitRemote) (string, error) {
	var apiURL string
	switch remote.Provider {
	case "github":
		apiURL = fmt.Sprintf("https://api.github.com/repos/%s/%s", url.PathEscape(remote.Owner), url.PathEscape(remote.Repo))
	case "gitlab":
		apiURL = fmt.Sprintf("https://%s/api/v4/projects/%s", remote.Host, url.PathEscape(remote.projectPath()))
	default:
		apiURL = fmt.Sprintf("https://%s/api/v1/repos/%s/%s", remote.Host, url.PathEscape(remote.Owner), url.PathEscape(remote.Repo))
	}
	resp, err := knowledgeGET(ctx, apiURL, remote.Provider, "")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("failed to read repository metadata (HTTP %d)", resp.StatusCode)
	}
	var payload struct {
		DefaultBranch string `json:"default_branch"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return "", fmt.Errorf("decode repository metadata: %w", err)
	}
	if strings.TrimSpace(payload.DefaultBranch) == "" {
		return "main", nil
	}
	return payload.DefaultBranch, nil
}

func fetchKnowledgeTreeHTTP(ctx context.Context, remote gitRemote, refOverride string) (string, []knowledgeTreeEntry, error) {
	ref := strings.TrimSpace(refOverride)
	if ref == "" {
		var err error
		ref, err = resolveDefaultRefHTTP(ctx, remote)
		if err != nil {
			return "", nil, err
		}
	}
	if remote.Provider == "gitlab" {
		entries, err := fetchGitLabTreeHTTP(ctx, remote, ref)
		return ref, entries, err
	}
	var apiURL string
	if remote.Provider == "github" {
		apiURL = fmt.Sprintf("https://api.github.com/repos/%s/%s/git/trees/%s?recursive=1",
			url.PathEscape(remote.Owner), url.PathEscape(remote.Repo), url.PathEscape(ref))
	} else {
		apiURL = fmt.Sprintf("https://%s/api/v1/repos/%s/%s/git/trees/%s?recursive=true",
			remote.Host, url.PathEscape(remote.Owner), url.PathEscape(remote.Repo), url.PathEscape(ref))
	}
	resp, err := knowledgeGET(ctx, apiURL, remote.Provider, "")
	if err != nil {
		return "", nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", nil, fmt.Errorf("failed to list repository tree (HTTP %d)", resp.StatusCode)
	}
	var payload struct {
		Tree []knowledgeTreeItem `json:"tree"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return "", nil, fmt.Errorf("decode repository tree: %w", err)
	}
	return ref, filterKnowledgeTree(payload.Tree), nil
}

type knowledgeTreeItem struct {
	Path string `json:"path"`
	Type string `json:"type"`
	Size int64  `json:"size"`
}

func filterKnowledgeTree(items []knowledgeTreeItem) []knowledgeTreeEntry {
	entries := make([]knowledgeTreeEntry, 0, len(items))
	for _, item := range items {
		if item.Path == "" {
			continue
		}
		if strings.HasPrefix(item.Path, ".git/") || strings.Contains(item.Path, "/node_modules/") || strings.HasPrefix(item.Path, "node_modules/") {
			continue
		}
		kind := item.Type
		if kind != "blob" && kind != "tree" {
			continue
		}
		entries = append(entries, knowledgeTreeEntry{Path: item.Path, Type: kind, Size: item.Size})
	}
	return entries
}

func fetchGitLabTreeHTTP(ctx context.Context, remote gitRemote, ref string) ([]knowledgeTreeEntry, error) {
	projectID := url.PathEscape(remote.projectPath())
	var items []knowledgeTreeItem
	page := "1"
	for page != "" {
		apiURL := fmt.Sprintf("https://%s/api/v4/projects/%s/repository/tree?ref=%s&recursive=true&per_page=100&page=%s",
			remote.Host, projectID, url.QueryEscape(ref), url.QueryEscape(page))
		resp, err := knowledgeGET(ctx, apiURL, remote.Provider, "")
		if err != nil {
			return nil, err
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			return nil, fmt.Errorf("failed to list repository tree (HTTP %d)", resp.StatusCode)
		}
		var pageItems []knowledgeTreeItem
		if err := json.NewDecoder(resp.Body).Decode(&pageItems); err != nil {
			resp.Body.Close()
			return nil, fmt.Errorf("decode repository tree: %w", err)
		}
		resp.Body.Close()
		items = append(items, pageItems...)
		page = strings.TrimSpace(resp.Header.Get("X-Next-Page"))
	}
	return filterKnowledgeTree(items), nil
}

func fetchGitLabBranchesHTTP(ctx context.Context, remote gitRemote) ([]string, error) {
	projectID := url.PathEscape(remote.projectPath())
	var all []string
	page := "1"
	for page != "" && len(all) < 3000 {
		apiURL := fmt.Sprintf("https://%s/api/v4/projects/%s/repository/branches?per_page=100&page=%s",
			remote.Host, projectID, url.QueryEscape(page))
		resp, err := knowledgeGET(ctx, apiURL, remote.Provider, "")
		if err != nil {
			return nil, err
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			return nil, fmt.Errorf("failed to list branches (HTTP %d)", resp.StatusCode)
		}
		var items []knowledgeBranchItem
		if err := json.NewDecoder(resp.Body).Decode(&items); err != nil {
			resp.Body.Close()
			return nil, fmt.Errorf("decode branches: %w", err)
		}
		resp.Body.Close()
		for _, it := range items {
			if strings.TrimSpace(it.Name) != "" {
				all = append(all, it.Name)
			}
		}
		page = strings.TrimSpace(resp.Header.Get("X-Next-Page"))
	}
	return all, nil
}

type knowledgeBranchItem struct {
	Name string `json:"name"`
}

func fetchKnowledgeBranchesHTTP(ctx context.Context, remote gitRemote) ([]string, string, error) {
	if remote.Provider == "gitlab" {
		names, err := fetchGitLabBranchesHTTP(ctx, remote)
		if err != nil {
			return nil, "", err
		}
		def, derr := resolveDefaultRefHTTP(ctx, remote)
		if derr != nil {
			return names, "", nil
		}
		return names, def, nil
	}
	var apiURL string
	if remote.Provider == "github" {
		apiURL = fmt.Sprintf("https://api.github.com/repos/%s/%s/branches?per_page=100",
			url.PathEscape(remote.Owner), url.PathEscape(remote.Repo))
	} else {
		apiURL = fmt.Sprintf("https://%s/api/v1/repos/%s/%s/branches?limit=0",
			remote.Host, url.PathEscape(remote.Owner), url.PathEscape(remote.Repo))
	}
	resp, err := knowledgeGET(ctx, apiURL, remote.Provider, "")
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("failed to list branches (HTTP %d)", resp.StatusCode)
	}
	var items []knowledgeBranchItem
	if err := json.NewDecoder(resp.Body).Decode(&items); err != nil {
		return nil, "", fmt.Errorf("decode branches: %w", err)
	}
	names := make([]string, 0, len(items))
	for _, it := range items {
		if strings.TrimSpace(it.Name) != "" {
			names = append(names, it.Name)
		}
	}
	def, err := resolveDefaultRefHTTP(ctx, remote)
	if err != nil {
		return names, "", nil
	}
	return names, def, nil
}

// knowledgeFileEndpoint returns the provider-specific raw-file URL and the
// Accept header that asks for bytes rather than a base64 JSON envelope.
func knowledgeFileEndpoint(remote gitRemote, ref, filePath string) (string, string) {
	encodedPath := escapeRepoPath(filePath)
	switch remote.Provider {
	case "github":
		return fmt.Sprintf("https://api.github.com/repos/%s/%s/contents/%s?ref=%s",
				url.PathEscape(remote.Owner), url.PathEscape(remote.Repo), encodedPath, url.QueryEscape(ref)),
			"application/vnd.github.raw"
	case "gitlab":
		return fmt.Sprintf("https://%s/api/v4/projects/%s/repository/files/%s/raw?ref=%s",
			remote.Host, url.PathEscape(remote.projectPath()), url.PathEscape(filePath), url.QueryEscape(ref)), ""
	default:
		return fmt.Sprintf("https://%s/api/v1/repos/%s/%s/raw/%s?ref=%s",
			remote.Host, url.PathEscape(remote.Owner), url.PathEscape(remote.Repo), encodedPath, url.QueryEscape(ref)), ""
	}
}

// openKnowledgeFile issues the raw-file request and normalizes the statuses
// both readers care about. The caller owns the returned body.
func openKnowledgeFile(ctx context.Context, client *http.Client, remote gitRemote, ref, filePath string) (*http.Response, error) {
	apiURL, accept := knowledgeFileEndpoint(remote, ref, filePath)
	resp, err := knowledgeGETWith(ctx, client, apiURL, remote.Provider, accept)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusNotFound {
		resp.Body.Close()
		return nil, errKnowledgeFileNotFound
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("failed to read %s (HTTP %d)", filePath, resp.StatusCode)
	}
	return resp, nil
}

// fetchKnowledgeFileHTTP reads the preview-sized slice of a file. Anything past
// the cap is dropped and reported, because the preview cannot show it anyway.
func fetchKnowledgeFileHTTP(ctx context.Context, remote gitRemote, ref, filePath string) ([]byte, bool, error) {
	resp, err := openKnowledgeFile(ctx, knowledgeHTTPClient, remote, ref, filePath)
	if err != nil {
		return nil, false, err
	}
	defer resp.Body.Close()
	return readKnowledgeBody(resp.Body, knowledgeMaxFileBytes)
}

// fetchKnowledgeFileDownloadHTTP reads a whole file for download. It shares the
// preview's cap shape only so an oversized blob is reported instead of silently
// truncated — the caller turns that into an error, never into a short file.
func fetchKnowledgeFileDownloadHTTP(ctx context.Context, remote gitRemote, ref, filePath string) ([]byte, bool, error) {
	resp, err := openKnowledgeFile(ctx, knowledgeDownloadHTTPClient, remote, ref, filePath)
	if err != nil {
		return nil, false, err
	}
	defer resp.Body.Close()
	return readKnowledgeBody(resp.Body, knowledgeMaxDownloadBytes)
}

// readKnowledgeBody reads at most limit bytes and reports whether the source
// held more. The extra byte read is what tells "exactly limit" — a complete
// file — apart from "over limit", which is not.
func readKnowledgeBody(r io.Reader, limit int64) ([]byte, bool, error) {
	body, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, false, err
	}
	if int64(len(body)) > limit {
		return body[:limit], true, nil
	}
	return body, false, nil
}

func knowledgeGET(ctx context.Context, apiURL, provider, accept string) (*http.Response, error) {
	return knowledgeGETWith(ctx, knowledgeHTTPClient, apiURL, provider, accept)
}

func knowledgeGETWith(ctx context.Context, client *http.Client, apiURL, provider, accept string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "multica-knowledge")
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	token := knowledgeTokenFromContext(ctx)
	if token == "" && provider != "github" {
		token = strings.TrimSpace(os.Getenv("KNOWLEDGE_GIT_TOKEN"))
	}
	if provider == "github" {
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		} else {
			addGitHubAuthHeader(req)
		}
	} else if token != "" {
		if provider == "gitlab" {
			req.Header.Set("PRIVATE-TOKEN", token)
		} else {
			req.Header.Set("Authorization", "token "+token)
		}
	}
	return client.Do(req)
}
