// Isolated test upstream: it accepts an OpenAI-shaped request then delays
// longer than the fault-injection relay deadline.
package main

import (
	"net/http"
	"time"
)

func main() {
	http.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(3 * time.Second)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"error":{"message":"late response"}}`))
	})
	_ = http.ListenAndServe(":8088", nil)
}
