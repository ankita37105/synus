package connectortools

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/synus/hub/internal/connectors"
)

var (
	reRepo = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,100}/[A-Za-z0-9_.-]{1,100}$`)
	rePath = regexp.MustCompile(`^[^\x00-\x1f]{0,500}$`)
)

func (e *env) githubTools(c connectors.Connector) []Tool {
	id := c.ID
	return e.withDescribers(id, []Tool{
		{Name: "github_search", Description: "Search GitHub. kind: repos (default), issues (issues and PRs), or code.",
			Params: schema(`{"query":{"type":"string","description":"GitHub search syntax"},"kind":{"type":"string","enum":["repos","issues","code"]},"max_results":{"type":"integer","description":"1-20, default 10"}}`, "query"),
			Run:    e.audited(id, "github_search", e.ghSearch(id))},
		{Name: "github_read", Description: "Read from GitHub. kind: file (repo file or directory listing; optional ref), issue, pr, or repo (summary).",
			Params: schema(`{"repo":{"type":"string","description":"owner/name"},"kind":{"type":"string","enum":["file","issue","pr","repo"]},"path":{"type":"string"},"ref":{"type":"string"},"number":{"type":"integer"}}`, "repo", "kind"),
			Run:    e.audited(id, "github_read", e.ghRead(id))},
		{Name: "github_create_issue", Description: "Create an issue in a repository.",
			Params:     schema(`{"repo":{"type":"string","description":"owner/name"},"title":{"type":"string"},"body":{"type":"string"},"labels":{"type":"array","items":{"type":"string"}}}`, "repo", "title"),
			Run:        e.audited(id, "github_create_issue", e.ghCreateIssue(id)),
			SideEffect: true},
		{Name: "github_comment", Description: "Comment on an issue or pull request.",
			Params:     schema(`{"repo":{"type":"string","description":"owner/name"},"number":{"type":"integer"},"body":{"type":"string"}}`, "repo", "number", "body"),
			Run:        e.audited(id, "github_comment", e.ghComment(id)),
			SideEffect: true},
	})
}

var ghHdr = map[string]string{"Accept": "application/vnd.github+json", "X-GitHub-Api-Version": "2022-11-28"}

func ghHeaders(json bool) map[string]string {
	m := map[string]string{}
	for k, v := range ghHdr {
		m[k] = v
	}
	if json {
		m["Content-Type"] = "application/json"
	}
	return m
}

func (e *env) gh(ctx context.Context, userID, conn, method, path string, body any) ([]byte, error) {
	var rd = jsonBodyOrNil(body)
	b, _, err := e.apiCall(ctx, userID, conn, method, e.opt.GitHubBase+path, ghHeaders(body != nil), rd, "github")
	return b, err
}

func repoPath(repo string) (string, error) {
	if !reRepo.MatchString(repo) || strings.Contains(repo, "..") {
		return "", errors.New("repo must look like owner/name")
	}
	return "/repos/" + repo, nil
}

func (e *env) ghSearch(conn string) func(context.Context, string, json.RawMessage) (string, error) {
	return func(ctx context.Context, userID string, args json.RawMessage) (string, error) {
		var a struct {
			Query string `json:"query"`
			Kind  string `json:"kind"`
			Max   int    `json:"max_results"`
		}
		if err := decode(args, &a); err != nil {
			return "", err
		}
		if strings.TrimSpace(a.Query) == "" {
			return "", errors.New("query is required")
		}
		var ep string
		switch a.Kind {
		case "", "repos":
			ep = "repositories"
		case "issues":
			ep = "issues"
		case "code":
			ep = "code"
		default:
			return "", errors.New("kind must be repos, issues or code")
		}
		q := url.Values{"q": {a.Query}, "per_page": {fmt.Sprint(intArg(a.Max, 10, 20))}}
		b, err := e.gh(ctx, userID, conn, "GET", "/search/"+ep+"?"+q.Encode(), nil)
		if err != nil {
			return "", err
		}
		var r struct {
			Total int `json:"total_count"`
			Items []struct {
				FullName    string `json:"full_name"`
				Description string `json:"description"`
				Stars       int    `json:"stargazers_count"`
				Title       string `json:"title"`
				Number      int    `json:"number"`
				State       string `json:"state"`
				HTMLURL     string `json:"html_url"`
				Name        string `json:"name"`
				Path        string `json:"path"`
				Repository  struct {
					FullName string `json:"full_name"`
				} `json:"repository"`
				PullRequest *struct{} `json:"pull_request"`
			} `json:"items"`
		}
		if err := json.Unmarshal(b, &r); err != nil {
			return "", errors.New("github: unexpected response")
		}
		if len(r.Items) == 0 {
			return "No results.", nil
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "%d total results\n", r.Total)
		for _, it := range r.Items {
			switch ep {
			case "repositories":
				fmt.Fprintf(&sb, "%s | stars %d | %s | %s\n", it.FullName, it.Stars, clip(oneLine(it.Description), 160), it.HTMLURL)
			case "issues":
				kind := "issue"
				if it.PullRequest != nil {
					kind = "pr"
				}
				repo := strings.TrimPrefix(it.HTMLURL, "https://github.com/")
				fmt.Fprintf(&sb, "%s #%d [%s %s] %s | %s\n", repoOfIssueURL(repo), it.Number, kind, it.State, clip(oneLine(it.Title), 160), it.HTMLURL)
			default:
				fmt.Fprintf(&sb, "%s:%s | %s\n", it.Repository.FullName, it.Path, it.HTMLURL)
			}
		}
		return sb.String(), nil
	}
}

// repoOfIssueURL turns "owner/name/issues/5" into "owner/name".
func repoOfIssueURL(s string) string {
	parts := strings.Split(s, "/")
	if len(parts) >= 2 {
		return parts[0] + "/" + parts[1]
	}
	return s
}

func (e *env) ghRead(conn string) func(context.Context, string, json.RawMessage) (string, error) {
	return func(ctx context.Context, userID string, args json.RawMessage) (string, error) {
		var a struct {
			Repo   string `json:"repo"`
			Kind   string `json:"kind"`
			Path   string `json:"path"`
			Ref    string `json:"ref"`
			Number int    `json:"number"`
		}
		if err := decode(args, &a); err != nil {
			return "", err
		}
		rp, err := repoPath(a.Repo)
		if err != nil {
			return "", err
		}
		switch a.Kind {
		case "repo":
			b, err := e.gh(ctx, userID, conn, "GET", rp, nil)
			if err != nil {
				return "", err
			}
			var r struct {
				FullName, Description, Language, DefaultBranch string
				Stars                                          int    `json:"stargazers_count"`
				OpenIssues                                     int    `json:"open_issues_count"`
				Private                                        bool   `json:"private"`
				HTMLURL                                        string `json:"html_url"`
			}
			if json.Unmarshal(b, &r) != nil {
				return "", errors.New("github: unexpected response")
			}
			var m map[string]any
			_ = json.Unmarshal(b, &m)
			return fmt.Sprintf("%v\n%v\nlanguage: %v | default branch: %v | stars: %d | open issues: %d | private: %t\n%s",
				m["full_name"], oneLine(fmt.Sprint(orEmpty(m["description"]))), orEmpty(m["language"]), m["default_branch"], r.Stars, r.OpenIssues, r.Private, r.HTMLURL), nil
		case "file":
			if !rePath.MatchString(a.Path) || strings.Contains(a.Path, "..") {
				return "", errors.New("invalid path")
			}
			p := rp + "/contents/" + escapePath(a.Path)
			if a.Ref != "" {
				p += "?ref=" + url.QueryEscape(a.Ref)
			}
			b, err := e.gh(ctx, userID, conn, "GET", p, nil)
			if err != nil {
				return "", err
			}
			var dir []struct{ Name, Type string }
			if json.Unmarshal(b, &dir) == nil && len(dir) > 0 {
				var sb strings.Builder
				for _, d := range dir {
					fmt.Fprintf(&sb, "%s %s\n", d.Type, d.Name)
				}
				return sb.String(), nil
			}
			var f struct {
				Type, Encoding, Content string
				Size                    int
			}
			if json.Unmarshal(b, &f) != nil {
				return "", errors.New("github: unexpected response")
			}
			if f.Type != "file" || f.Encoding != "base64" {
				return "", fmt.Errorf("%s is not a readable file (type %s)", a.Path, f.Type)
			}
			raw, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(f.Content, "\n", ""))
			if err != nil {
				return "", errors.New("github: bad file encoding")
			}
			return strings.ToValidUTF8(string(raw), ""), nil
		case "issue", "pr":
			if a.Number <= 0 {
				return "", errors.New("number is required")
			}
			seg := "issues"
			if a.Kind == "pr" {
				seg = "pulls"
			}
			b, err := e.gh(ctx, userID, conn, "GET", fmt.Sprintf("%s/%s/%d", rp, seg, a.Number), nil)
			if err != nil {
				return "", err
			}
			var it struct {
				Title, Body, State string
				User               struct{ Login string }
				Labels             []struct{ Name string }
				Head               struct{ Ref string }
				Base               struct{ Ref string }
				Merged             bool
			}
			if json.Unmarshal(b, &it) != nil {
				return "", errors.New("github: unexpected response")
			}
			var sb strings.Builder
			fmt.Fprintf(&sb, "#%d %s [%s] by %s\n", a.Number, oneLine(it.Title), it.State, it.User.Login)
			if a.Kind == "pr" {
				fmt.Fprintf(&sb, "%s -> %s (merged: %t)\n", it.Head.Ref, it.Base.Ref, it.Merged)
			}
			if len(it.Labels) > 0 {
				var ls []string
				for _, l := range it.Labels {
					ls = append(ls, l.Name)
				}
				fmt.Fprintf(&sb, "labels: %s\n", strings.Join(ls, ", "))
			}
			sb.WriteString("\n" + clip(it.Body, 6000) + "\n")
			cb, err := e.gh(ctx, userID, conn, "GET", fmt.Sprintf("%s/issues/%d/comments?per_page=10", rp, a.Number), nil)
			if err == nil {
				var cs []struct {
					Body string
					User struct{ Login string }
				}
				if json.Unmarshal(cb, &cs) == nil {
					for _, c := range cs {
						fmt.Fprintf(&sb, "\n--- %s:\n%s\n", c.User.Login, clip(c.Body, 1500))
					}
				}
			}
			return sb.String(), nil
		}
		return "", errors.New("kind must be file, issue, pr or repo")
	}
}

func orEmpty(v any) any {
	if v == nil {
		return ""
	}
	return v
}

func escapePath(p string) string {
	parts := strings.Split(strings.Trim(p, "/"), "/")
	for i := range parts {
		parts[i] = url.PathEscape(parts[i])
	}
	return strings.Join(parts, "/")
}

func (e *env) ghCreateIssue(conn string) func(context.Context, string, json.RawMessage) (string, error) {
	return func(ctx context.Context, userID string, args json.RawMessage) (string, error) {
		var a struct {
			Repo   string   `json:"repo"`
			Title  string   `json:"title"`
			Body   string   `json:"body"`
			Labels []string `json:"labels"`
		}
		if err := decode(args, &a); err != nil {
			return "", err
		}
		rp, err := repoPath(a.Repo)
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(a.Title) == "" {
			return "", errors.New("title is required")
		}
		if len(a.Body) > 60000 {
			return "", errors.New("body is too long")
		}
		body := map[string]any{"title": a.Title, "body": a.Body}
		if len(a.Labels) > 0 {
			body["labels"] = a.Labels
		}
		b, err := e.gh(ctx, userID, conn, "POST", rp+"/issues", body)
		if err != nil {
			return "", err
		}
		var r struct {
			Number  int    `json:"number"`
			HTMLURL string `json:"html_url"`
		}
		_ = json.Unmarshal(b, &r)
		return fmt.Sprintf("Issue #%d created: %s", r.Number, r.HTMLURL), nil
	}
}

func (e *env) ghComment(conn string) func(context.Context, string, json.RawMessage) (string, error) {
	return func(ctx context.Context, userID string, args json.RawMessage) (string, error) {
		var a struct {
			Repo   string `json:"repo"`
			Number int    `json:"number"`
			Body   string `json:"body"`
		}
		if err := decode(args, &a); err != nil {
			return "", err
		}
		rp, err := repoPath(a.Repo)
		if err != nil {
			return "", err
		}
		if a.Number <= 0 || strings.TrimSpace(a.Body) == "" {
			return "", errors.New("number and body are required")
		}
		if len(a.Body) > 60000 {
			return "", errors.New("body is too long")
		}
		b, err := e.gh(ctx, userID, conn, "POST", fmt.Sprintf("%s/issues/%d/comments", rp, a.Number), map[string]string{"body": a.Body})
		if err != nil {
			return "", err
		}
		var r struct {
			HTMLURL string `json:"html_url"`
		}
		_ = json.Unmarshal(b, &r)
		return "Comment posted: " + r.HTMLURL, nil
	}
}
