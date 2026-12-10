package git

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGetCommitSummariesExcludesBodiesAndDiffs(t *testing.T) {
	SetupTest(t)
	defer TeardownTest(t)

	CommitToBare(t, "thomas", "gist1", map[string]string{"file.txt": "secret content"})

	summaries, err := GetCommitSummaries("thomas", "gist1", "HEAD", 10)
	require.NoError(t, err)
	require.Len(t, summaries, 1)
	require.NotEmpty(t, summaries[0].Hash)
	require.Equal(t, "thomas", summaries[0].Author)
	require.Equal(t, "Opengist commit", summaries[0].Subject)
	require.NotZero(t, summaries[0].Timestamp)

	require.NotContains(t, summaries, "secret content")
}
