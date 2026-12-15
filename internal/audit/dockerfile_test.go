package audit

import "testing"

func TestParseDockerfileStagesAndUsers(t *testing.T) {
	src := `FROM golang:1.26 AS build
RUN go build ./...

from gcr.io/distroless/static AS api
USER 65532

FROM build AS payments-build
FROM --platform=linux/amd64 alpine:3.22 AS payments
COPY --from=payments-build /p /p
USER app
`
	st := parseDockerfile(src)
	if len(st) != 4 {
		t.Fatalf("stages = %+v", st)
	}
	want := []string{"build", "api", "payments-build", "payments"}
	for i, s := range st {
		if s.Name != want[i] {
			t.Errorf("stage %d name = %q, want %q", i, s.Name, want[i])
		}
	}
	if st[1].User != "65532" || st[3].User != "app" || st[3].Base != "alpine:3.22" {
		t.Errorf("stages = %+v", st)
	}
	if st[1].Line != 4 {
		t.Errorf("api FROM line = %d, want 4", st[1].Line)
	}
	var names []string
	for _, s := range runtimeStages(st, []string{"api", "payments"}) {
		names = append(names, s.Name)
	}
	if len(names) != 2 || names[0] != "api" || names[1] != "payments" {
		t.Errorf("runtime stages = %v, want [api payments]", names)
	}
}

func TestParseDockerfileContinuationAndComments(t *testing.T) {
	src := "FROM golang:1.26 AS build\nRUN go build \\\n  -o /ferry ./cmd/ferry\n# USER root\nFROM scratch\nCOPY --from=build /ferry /ferry\n"
	st := parseDockerfile(src)
	if len(st) != 2 {
		t.Fatalf("stages = %+v", st)
	}
	if st[0].User != "" || st[1].User != "" {
		t.Errorf("a comment set USER: %+v", st)
	}
	if st[1].Line != 5 {
		t.Errorf("second FROM line = %d, want 5", st[1].Line)
	}
}
