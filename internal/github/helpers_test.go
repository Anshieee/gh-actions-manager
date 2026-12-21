package github

import "time"

const (
	shaA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	shaB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	shaC = "cccccccccccccccccccccccccccccccccccccccc"
)

// sampleWorkflow is a workflow file's content, for the file requests.
const sampleWorkflow = `name: CI
on: [push]
jobs:
  build:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v3.5.0
`

// at returns a time on 2026-12-19, UTC.
func at(clock string) time.Time {
	t, err := time.Parse(time.RFC3339, "2026-12-19T"+clock+"Z")
	if err != nil {
		panic(err)
	}
	return t
}
