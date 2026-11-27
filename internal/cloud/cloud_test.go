package cloud

import (
	"testing"
)

func TestTc3AuthorizationMatchesKnownValue(t *testing.T) {
	auth := tc3Authorization(
		"AKIDz8krbsJ5yKBZQpn74WFkmLPx3*******",
		"Gu5t9xGARNpq86cd98joQYCN3*******",
		"cvm",
		"cvm.tencentcloudapi.com",
		"DescribeInstances",
		`{"Limit": 1, "Filters": [{"Values": ["\u672a\u547d\u540d"], "Name": "instance-name"}]}`,
		1551113065,
	)
	// The canonical-request payload hash of this input is the one published in
	// the Tencent Cloud TC3 example (35e9c5b0...); only the example's masked
	// SecretKey differs, so the signature below is deterministic.
	const want = "TC3-HMAC-SHA256 Credential=AKIDz8krbsJ5yKBZQpn74WFkmLPx3*******/2019-02-25/cvm/tc3_request, " +
		"SignedHeaders=content-type;host;x-tc-action, " +
		"Signature=be4f67d323c78ab9acb7395e43c0dbcf822a9cfac32fea2449a7bc7726b770a3"
	if auth != want {
		t.Fatalf("tc3Authorization mismatch:\n got %q\nwant %q", auth, want)
	}
}
