package httpx

import (
	"bufio"
	"fmt"
	"net/http"
	"strings"
)

// ReadSSE reads a server-sent-events body, calling onData for each
// `data:` payload. A payload of "[DONE]" ends the stream. The body is
// closed by this function. Lines that are not data lines are ignored.
func ReadSSE(resp *http.Response, onData func([]byte) error) error {
	defer resp.Body.Close()
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" {
			continue
		}
		if data == "[DONE]" {
			return nil
		}
		if err := onData([]byte(data)); err != nil {
			return err
		}
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("read stream: %w", err)
	}
	return nil
}
