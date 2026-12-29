package eventactions

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

const (
	githubHost           = "github.com"
	eastAsianPunctuation = `\x{ff0c}\x{3002}\x{ff01}\x{ff1f}\x{3001}\x{ff1b}\x{ff1a}`
)

var (
	sourceURL   = regexp.MustCompile(`https://[^\s<>"'\x60\p{Ps}\p{Pe}\p{Pi}\p{Pf}` + eastAsianPunctuation + `]+`)
	repoSegment = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,99}$`)
	gitSHA      = regexp.MustCompile(`^[a-f0-9]{40}$`)
)

type MRRef struct {
	Host   string
	Repo   string
	Number int64
}

func (r MRRef) URL() string {
	route := "/pull/"
	return "https://" + r.Host + "/" + r.Repo + route + strconv.FormatInt(r.Number, 10)
}

func (r MRRef) valid() bool {
	if r.Number <= 0 || len(r.Repo) > 255 {
		return false
	}
	parts := strings.Split(r.Repo, "/")
	if r.Host != githubHost || len(parts) != 2 {
		return false
	}
	for _, part := range parts {
		if !repoSegment.MatchString(part) || strings.HasSuffix(part, ".git") {
			return false
		}
	}
	return true
}

type ReviewRevision struct {
	MR      MRRef
	HeadSHA string
	BaseSHA string
}

func (r ReviewRevision) Key() string {
	return r.MR.URL() + "@" + r.HeadSHA
}

func FindMR(content string) (MRRef, bool) {
	var found MRRef
	for _, raw := range sourceURL.FindAllString(content, -1) {
		r, ok := parseMR(raw)
		if !ok {
			continue
		}
		if found.Number != 0 && found != r {
			return MRRef{}, false
		}
		found = r
	}
	return found, found.Number != 0
}

func parseMR(raw string) (MRRef, bool) {
	u, err := url.Parse(strings.TrimRight(raw, ".,!?;"))
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || u.RawPath != "" {
		return MRRef{}, false
	}
	host := strings.ToLower(u.Host)
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	switch host {
	case githubHost:
		if len(parts) == 5 && (parts[4] == "files" || parts[4] == "commits" || parts[4] == "checks") {
			parts = parts[:4]
		}
		if len(parts) != 4 || parts[2] != "pull" {
			return MRRef{}, false
		}
	default:
		return MRRef{}, false
	}
	n, err := strconv.ParseInt(parts[len(parts)-1], 10, 64)
	if err != nil || strings.HasPrefix(parts[len(parts)-1], "+") {
		return MRRef{}, false
	}
	repo := strings.Join(parts[:len(parts)-2], "/")
	if host == githubHost {
		repo = strings.ToLower(repo)
	}
	r := MRRef{Host: host, Repo: repo, Number: n}
	return r, r.valid()
}
