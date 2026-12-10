package git

import (
	"bytes"
	"os/exec"
	"strconv"
	"strings"
)

type CommitSummary struct {
	Hash      string
	Author    string
	Email     string
	Timestamp int64
	Subject   string
}

// GetCommitSummaries returns only commit metadata and subjects. It deliberately
// does not read diffs or commit bodies, which lets push notifications include
// a commit summary without exposing private gist contents.
func GetCommitSummaries(user string, gist string, revisionRange string, limit int) ([]CommitSummary, error) {
	repositoryPath := RepositoryPath(user, gist)

	args := []string{
		"--no-pager",
		"log",
		"-n",
		strconv.Itoa(limit),
		"--format=format:%H%x1f%an%x1f%ae%x1f%at%x1f%s%x1e",
		"--end-of-options",
		revisionRange,
	}
	cmd := exec.Command("git", args...)
	cmd.Dir = repositoryPath

	output, err := cmd.Output()
	if err != nil {
		return nil, err
	}

	records := bytes.Split(bytes.Trim(output, "\x1e\n"), []byte{0x1e})
	summaries := make([]CommitSummary, 0, len(records))
	for _, record := range records {
		record = bytes.TrimSpace(record)
		if len(record) == 0 {
			continue
		}

		fields := strings.Split(string(record), "\x1f")
		if len(fields) != 5 {
			continue
		}

		timestamp, _ := strconv.ParseInt(fields[3], 10, 64)
		summaries = append(summaries, CommitSummary{
			Hash:      fields[0],
			Author:    fields[1],
			Email:     fields[2],
			Timestamp: timestamp,
			Subject:   fields[4],
		})
	}

	return summaries, nil
}
