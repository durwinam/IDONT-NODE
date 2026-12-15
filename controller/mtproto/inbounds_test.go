package mtproto

import (
	"crypto/hmac"
	"crypto/sha256"
	"testing"
)

func TestMatchHello(t *testing.T) {
	key := []byte("0123456789abcdef")
	record := make([]byte, 100)
	copy(record, []byte{0x16, 0x03, 0x01, 0x00, 95, 0x01})
	mac := hmac.New(sha256.New, key)
	mac.Write(record)
	copy(record[11:43], mac.Sum(nil))
	if !matchHello(record, "ee30313233343536373839616263646566612e636f6d") {
		t.Fatal("signed hello was not matched")
	}
	if matchHello(record, "ee00000000000000000000000000000000612e636f6d") {
		t.Fatal("wrong secret matched")
	}
}

func TestParseQuota(t *testing.T) {
	if n, err := ParseQuota("1.5 GB"); err != nil || n != 3<<29 {
		t.Fatal(n, err)
	}
	if _, err := ParseQuota("abc"); err == nil {
		t.Fatal("expected error")
	}
}
