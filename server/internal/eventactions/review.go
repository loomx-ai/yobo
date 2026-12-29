package eventactions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

func (c CLI) ReviewHead(ctx context.Context, ref MRRef) (ReviewRevision, error) {
	if !ref.valid() {
		return ReviewRevision{}, errors.New("Invalid merge request reference.")
	}
	raw, _, err := runCLI(ctx, c.GH, "gh", []string{"api", "--hostname", githubHost, "--method", "GET",
		fmt.Sprintf("repos/%s/pulls/%d", ref.Repo, ref.Number)})
	if err != nil {
		return ReviewRevision{}, err
	}
	type commit struct{ SHA string }
	var pr struct {
		Number  int64
		HTMLURL string `json:"html_url"`
		Head    commit
		Base    commit
	}
	if json.Unmarshal(raw, &pr) != nil || pr.Number != ref.Number ||
		!gitSHA.MatchString(pr.Head.SHA) || !gitSHA.MatchString(pr.Base.SHA) {
		return ReviewRevision{}, errors.New("GitHub did not return the pull request's exact revisions.")
	}
	if canonical, ok := parseMR(pr.HTMLURL); !ok || canonical != ref {
		return ReviewRevision{}, errors.New("The pull request belongs to a different repository.")
	}
	return ReviewRevision{MR: ref, HeadSHA: pr.Head.SHA, BaseSHA: pr.Base.SHA}, nil
}

func (c CLI) ReviewDiff(ctx context.Context, rev ReviewRevision) (string, error) {
	if !rev.MR.valid() || !gitSHA.MatchString(rev.HeadSHA) || !gitSHA.MatchString(rev.BaseSHA) {
		return "", errors.New("The review does not have pinned revisions.")
	}
	comparison := rev.BaseSHA + "..." + rev.HeadSHA
	raw, _, err := runCLI(ctx, c.GH, "gh", []string{"api", "--hostname", githubHost, "--method", "GET",
		"--header", "Accept: application/vnd.github.diff", "repos/" + rev.MR.Repo + "/compare/" + comparison})
	if err != nil {
		return "", err
	}
	diff := string(raw)
	if diff != "" && !strings.HasPrefix(diff, "diff --git ") {
		return "", errors.New("GitHub did not return a comparison diff.")
	}
	if len(diff) > diffLimit {
		return "", errors.New("The comparison diff is too large for an automatic review.")
	}
	return diff, nil
}
