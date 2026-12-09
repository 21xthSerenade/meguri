package bedrock

import (
	"strings"
	"testing"
	"time"
)

// TestSigV4Vector pins the AWS SigV4 get-vanilla case: GET
// http://host.foo.com/ with host + x-amz-date headers, AKIDEXAMPLE /
// wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY, region us-east-1,
// service host, 20150830T123600Z. The expected signature was
// cross-checked against an independent Python implementation of the
// AWS SigV4 spec fed the same canonical request (same canonical
// request hash 597f49cd… → same signature); it is not copied from a
// remembered AWS page.
func TestSigV4Vector(t *testing.T) {
	now := time.Date(2015, 8, 30, 12, 36, 0, 0, time.UTC)
	auth, err := sign("GET", "http://host.foo.com/", map[string]string{
		"host":       "host.foo.com",
		"x-amz-date": "20150830T123600Z",
	}, "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
		"AKIDEXAMPLE", "wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY",
		"us-east-1", "host", now)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	want := "AWS4-HMAC-SHA256 Credential=AKIDEXAMPLE/20150830/us-east-1/host/aws4_request, " +
		"SignedHeaders=host;x-amz-date, Signature=04bbd8be3f53a608bfeb0fa783103c33b34f6c539bc7f73078fe7091cff47b54"
	if auth != want {
		t.Fatalf("Authorization = %q\nwant %q", auth, want)
	}
}

// TestSigV4HeaderOrder checks the signer sorts headers and signs the
// content hash header a real Converse call carries.
func TestSigV4HeaderOrder(t *testing.T) {
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	auth, err := sign("POST", "https://bedrock-runtime.us-east-1.amazonaws.com/model/x/converse",
		map[string]string{
			"x-amz-date":           "20261209T100000Z",
			"host":                 "bedrock-runtime.us-east-1.amazonaws.com",
			"x-amz-content-sha256": sha256Hex([]byte("{}")),
		}, sha256Hex([]byte("{}")), "AKID", "secret", "us-east-1", "bedrock-runtime", now)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	if !strings.Contains(auth, "SignedHeaders=host;x-amz-content-sha256;x-amz-date") {
		t.Fatalf("signed headers not sorted: %q", auth)
	}
	if !strings.HasPrefix(auth, "AWS4-HMAC-SHA256 Credential=AKID/20261209/us-east-1/bedrock-runtime/aws4_request") {
		t.Fatalf("credential scope wrong: %q", auth)
	}
}
