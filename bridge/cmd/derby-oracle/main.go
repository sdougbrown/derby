package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr, os.LookupEnv)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer, lookupEnv func(string) (string, bool)) int {
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}
	fs := flag.NewFlagSet("derby-oracle", flag.ContinueOnError)
	fs.SetOutput(stderr)
	baseURL := fs.String("base-url", "", "Derby base URL, for example http://127.0.0.1:47821")
	jobID := fs.String("job-id", "", "Derby job ID")
	dropAfter := fs.Int("drop-after", 1, "deliberately drop the first stream after N SSE events")
	pollInterval := fs.Duration("poll-interval", 250*time.Millisecond, "authoritative job polling interval after disconnect")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*baseURL) == "" || strings.TrimSpace(*jobID) == "" {
		fmt.Fprintln(stderr, "derby-oracle requires --base-url and --job-id")
		return 2
	}
	token, ok := lookupEnv("DERBY_OWNER_TOKEN")
	if !ok || strings.TrimSpace(token) == "" {
		fmt.Fprintln(stderr, "derby-oracle requires DERBY_OWNER_TOKEN")
		return 2
	}
	client := &http.Client{}
	lastEventID := ""
	remainingDrops := *dropAfter
	for {
		nextID, terminal, err := streamOnce(ctx, client, strings.TrimRight(*baseURL, "/"), *jobID, token, lastEventID, &remainingDrops)
		if nextID != "" {
			lastEventID = nextID
		}
		if terminal {
			return writeTerminalSnapshot(ctx, client, strings.TrimRight(*baseURL, "/"), *jobID, token, stdout, stderr)
		}
		if err != nil {
			fmt.Fprintf(stderr, "stream disconnected: %v\n", err)
		}
		for {
			body, terminal, pollErr := pollJob(ctx, client, strings.TrimRight(*baseURL, "/"), *jobID, token)
			if pollErr == nil {
				if terminal {
					if _, err := stdout.Write(body); err != nil {
						fmt.Fprintf(stderr, "write output: %v\n", err)
						return 1
					}
					if len(body) == 0 || body[len(body)-1] != '\n' {
						_, _ = stdout.Write([]byte("\n"))
					}
					return 0
				}
				break
			}
			fmt.Fprintf(stderr, "poll failed: %v\n", pollErr)
			select {
			case <-ctx.Done():
				fmt.Fprintf(stderr, "context cancelled: %v\n", ctx.Err())
				return 1
			case <-time.After(*pollInterval):
			}
		}
	}
}

func writeTerminalSnapshot(ctx context.Context, client *http.Client, baseURL, jobID, token string, stdout, stderr io.Writer) int {
	body, _, err := pollJob(ctx, client, baseURL, jobID, token)
	if err != nil {
		fmt.Fprintf(stderr, "poll terminal job: %v\n", err)
		return 1
	}
	if _, err := stdout.Write(body); err != nil {
		fmt.Fprintf(stderr, "write output: %v\n", err)
		return 1
	}
	if len(body) == 0 || body[len(body)-1] != '\n' {
		_, _ = stdout.Write([]byte("\n"))
	}
	return 0
}

func streamOnce(ctx context.Context, client *http.Client, baseURL, jobID, token, lastEventID string, remainingDrops *int) (string, bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/api/v1/jobs/"+jobID+"/events", nil)
	if err != nil {
		return lastEventID, false, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if lastEventID != "" {
		req.Header.Set("Last-Event-ID", lastEventID)
	}
	resp, err := client.Do(req)
	if err != nil {
		return lastEventID, false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return lastEventID, false, fmt.Errorf("stream status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	reader := bufio.NewReader(resp.Body)
	seen := 0
	for {
		event, err := readSSEEvent(reader)
		if err != nil {
			if err == io.EOF {
				return lastEventID, false, nil
			}
			return lastEventID, false, err
		}
		if event.Data == "" {
			continue
		}
		seen++
		if event.ID != "" {
			lastEventID = event.ID
		}
		if terminalSnapshot(event.Data) {
			return lastEventID, true, nil
		}
		if remainingDrops != nil && *remainingDrops > 0 && seen >= *remainingDrops {
			*remainingDrops = 0
			return lastEventID, false, nil
		}
	}
}

type sseEvent struct {
	ID   string
	Data string
}

func readSSEEvent(reader *bufio.Reader) (sseEvent, error) {
	var event sseEvent
	var data bytes.Buffer
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			if err == io.EOF && (event.ID != "" || data.Len() > 0) {
				event.Data = strings.TrimSuffix(data.String(), "\n")
				return event, nil
			}
			return sseEvent{}, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			event.Data = strings.TrimSuffix(data.String(), "\n")
			return event, nil
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		field, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		value = strings.TrimPrefix(value, " ")
		switch field {
		case "id":
			event.ID = value
		case "data":
			data.WriteString(value)
			data.WriteByte('\n')
		}
	}
}

func terminalSnapshot(data string) bool {
	var event struct {
		Type    string `json:"type"`
		Payload struct {
			Job struct {
				State string `json:"state"`
			} `json:"job"`
		} `json:"payload"`
	}
	if json.Unmarshal([]byte(data), &event) != nil || event.Type != "job.snapshot" {
		return false
	}
	switch event.Payload.Job.State {
	case "completed", "failed", "cancelled", "recovered":
		return true
	default:
		return false
	}
}

func pollJob(ctx context.Context, client *http.Client, baseURL, jobID, token string) ([]byte, bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/api/v1/jobs/"+jobID, nil)
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := client.Do(req)
	if err != nil {
		return nil, false, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, false, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, false, fmt.Errorf("poll status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var envelope struct {
		Data struct {
			State string `json:"state"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, false, err
	}
	switch envelope.Data.State {
	case "completed", "failed", "cancelled", "recovered":
		return body, true, nil
	default:
		return body, false, nil
	}
}
