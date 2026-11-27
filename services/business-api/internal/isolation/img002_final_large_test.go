package isolation

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"math/rand"
	"testing"
)

// A reproducible, opaque, high-entropy RGB image approximates a real supplier
// result without storing a large binary fixture or calling a paid supplier.
func img002FinalLargePNG(t testing.TB) []byte {
	t.Helper()
	const side = 1152
	im := image.NewNRGBA(image.Rect(0, 0, side, side))
	rng := rand.New(rand.NewSource(20261125))
	if _, err := rng.Read(im.Pix); err != nil {
		t.Fatal(err)
	}
	for i := 3; i < len(im.Pix); i += 4 {
		im.Pix[i] = 255
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, im); err != nil {
		t.Fatal(err)
	}
	if buf.Len() < 3500000 || buf.Len() > 4500000 {
		t.Fatalf("large fixture size=%d, want 3.5-4.5 MB", buf.Len())
	}
	return buf.Bytes()
}

// Validate bytes, not just the existence of a b64_json field or a 200 response.
// Failure messages deliberately omit the Base64 payload.
func assertIMG002FinalImage(t testing.TB, raw, expected []byte) {
	t.Helper()
	var result struct {
		Data []struct {
			B64 string `json:"b64_json"`
			URL string `json:"url"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatalf("invalid normalized response (bytes=%d): %v", len(raw), err)
	}
	if len(result.Data) != 1 || result.Data[0].URL != "" || result.Data[0].B64 == "" {
		t.Fatal("expected exactly one Base64 image and no URL")
	}
	decoded, err := base64.StdEncoding.Strict().DecodeString(result.Data[0].B64)
	if err != nil || !bytes.Equal(decoded, expected) {
		t.Fatalf("image payload mismatch: bytes=%d expected=%d sha256=%x", len(decoded), len(expected), sha256.Sum256(decoded))
	}
}

func TestIMG002FinalLargePNGFixture(t *testing.T) {
	data := img002FinalLargePNG(t)
	decoded, err := png.Decode(bytes.NewReader(data))
	if err != nil || decoded.Bounds() != image.Rect(0, 0, 1152, 1152) {
		t.Fatalf("fixture PNG invalid: %v", err)
	}
	raw, err := json.Marshal(map[string]any{"data": []map[string]string{{"b64_json": base64.StdEncoding.EncodeToString(data)}}})
	if err != nil {
		t.Fatal(err)
	}
	assertIMG002FinalImage(t, raw, data)
	t.Logf("synthetic PNG bytes=%d JSON bytes=%d sha256=%x", len(data), len(raw), sha256.Sum256(data))
}
