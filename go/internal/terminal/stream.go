package terminal

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

func decodeOutput(value string) []byte {
	result := []byte{}
	for i := 0; i < len(value); i++ {
		if value[i] == '\\' && i+3 < len(value) {
			if n, err := strconv.ParseUint(value[i+1:i+4], 8, 8); err == nil {
				result = append(result, byte(n))
				i += 3
				continue
			}
		}
		result = append(result, value[i])
	}
	return result
}

// snapshotHistory is how many lines of scrollback a viewer receives with the screen.
const snapshotHistory = 2000

// Stream attaches a read-only control client. Input remains a separately
// authenticated operation; the browser never supplies tmux command text.
func Stream(ctx context.Context, info Info, send func(map[string]any) error) error {
	if err := validateInfo(info); err != nil {
		return err
	}
	childCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	child := exec.CommandContext(childCtx, "tmux", "-S", info.Socket, "-C", "attach-session", "-f", "ignore-size", "-t", info.Session)
	stdin, err := child.StdinPipe()
	if err != nil {
		return err
	}
	defer stdin.Close()
	stdout, err := child.StdoutPipe()
	if err != nil {
		return err
	}
	if err = child.Start(); err != nil {
		return err
	}
	defer func() { cancel(); _ = child.Wait() }()
	timer := time.AfterFunc(5*time.Second, cancel)
	defer timer.Stop()
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 65536), maxCaptureBytes)
	phase, token := "attach", ""
	var block []string
	var screen screenCapture
	var dirty bool
	var captured int
	pane := ""
	snapshot := func() error {
		phase = "metadata"
		dirty = false
		captured = 0
		screen = screenCapture{}
		// Run the reads as one tmux command list. Querying the cursor in a second
		// round trip raced arriving output and could replay another window's bytes.
		// -J preserves the difference between soft wraps and explicit line breaks.
		_, err := fmt.Fprintf(stdin,
			"display-message -p -t %[1]s '%[2]s' ; capture-pane -e -J -p -S -%[3]d -E -1 -t %[1]s ; capture-pane -e -J -a -q -p -t %[1]s ; capture-pane -e -J -p -t %[1]s\n",
			info.Session, screenFormat, snapshotHistory)
		return err
	}
	for scanner.Scan() {
		line := scanner.Text()
		if token != "" {
			if line == "%error "+token {
				return errors.New("terminal rejected the viewer")
			}
			if line != "%end "+token {
				captured += len(line) + 2
				if captured > maxCaptureBytes {
					return errors.New("terminal snapshot is too large")
				}
				block = append(block, line)
				continue
			}
			token = ""
			switch phase {
			case "attach":
				if err = snapshot(); err != nil {
					return err
				}
			case "metadata":
				if len(block) != 1 {
					return errors.New("terminal dimensions unavailable")
				}
				if err = screen.readMetadata(block[0]); err != nil {
					return err
				}
				phase = "history"
			case "history":
				// For a pane with no history tmux returns the first visible row for -E -1.
				if screen.value("history_size") > 0 {
					screen.history = block
				}
				phase = "saved"
			case "saved":
				if screen.value("alternate_on") == 1 {
					screen.saved = block
				}
				phase = "screen"
			case "screen":
				if dirty {
					if err = snapshot(); err != nil {
						return err
					}
					break
				}
				pane = screen.pane
				data := screen.render(block)
				if err = send(map[string]any{"type": "snapshot", "pane": pane, "cols": screen.cols, "rows": screen.rows, "data": base64.StdEncoding.EncodeToString(data)}); err != nil {
					return err
				}
				timer.Stop()
				phase = "live"
			}
			block = nil
			continue
		}
		if strings.HasPrefix(line, "%begin ") {
			token = strings.TrimPrefix(line, "%begin ")
			block = nil
			continue
		}
		if strings.HasPrefix(line, "%output ") {
			parts := strings.SplitN(line, " ", 3)
			if len(parts) != 3 {
				continue
			}
			if phase == "live" && parts[1] == pane {
				if err = send(map[string]any{"type": "output", "data": base64.StdEncoding.EncodeToString(decodeOutput(parts[2]))}); err != nil {
					return err
				}
			}
		}
		if strings.HasPrefix(line, "%exit") {
			return nil
		}
		windows := strings.HasPrefix(line, "%session-window-changed ") || strings.HasPrefix(line, "%window-add ") || strings.HasPrefix(line, "%window-close ")
		if windows {
			if err = send(map[string]any{"type": "windows"}); err != nil {
				return err
			}
		}
		if windows || strings.HasPrefix(line, "%layout-change ") || strings.HasPrefix(line, "%window-pane-changed ") {
			dirty = true
			if phase == "live" {
				if err = snapshot(); err != nil {
					return err
				}
			}
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return scanner.Err()
}
