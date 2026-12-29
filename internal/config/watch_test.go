package config

import "testing"

func TestWatchWebhookLoopbackOnly(t *testing.T) {
	for a, ok := range map[string]bool{"": true, "127.0.0.1:7479": true, "[::1]:0": true, "localhost:80": true,
		"0.0.0.0:7479": false, ":7479": false, "192.0.2.1:80": false, "127.0.0.1": false, "127.0.0.1:http": false, "example.com:80": false} {
		if err := (WatchConfig{Webhook: a}).validate(); (err == nil) != ok {
			t.Errorf("%q: %v", a, err)
		}
	}
}
