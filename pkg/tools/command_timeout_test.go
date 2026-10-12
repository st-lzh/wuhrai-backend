package tools

import (
	"testing"
	"time"
)

func TestDefaultCommandTimeoutIsEightMinutes(t *testing.T) {
	if defaultCommandTimeout != 8*time.Minute {
		t.Fatalf("默认命令超时 = %v，期望 8m", defaultCommandTimeout)
	}
}

func TestHostFanoutUsesEightMinuteDefaultTimeout(t *testing.T) {
	got := readPositiveInt(map[string]any{}, "timeout", int(defaultCommandTimeout/time.Second), 1800)
	if got != 480 {
		t.Fatalf("批量命令默认超时 = %d 秒，期望 480 秒", got)
	}
}
