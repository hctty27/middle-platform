package api

import (
	"testing"

	"hitall.com/middle-platform/sdk-core/internal/model"
)

func TestDecodeOptionalIdentity(t *testing.T) {
	required := []string{"game_order_id", "amount", "attach"}
	cases := []struct {
		suffix string
		valid  bool
	}{
		{"", true}, {`,"user_id":1,"area_id":2147483647`, true},
		{`,"user_id":1,"area_id":2,"open_id":""`, true},
		{`,"user_id":null`, false}, {`,"open_id":null`, false},
		{`,"user_id":"1"`, false}, {`,"area_id":1.0`, false},
		{`,"open_id":3`, false}, {`,"user_id":1,"user_id":2`, false},
		{`,"User_ID":1`, false}, {`,"unknown":1`, false},
	}
	for _, tc := range cases {
		raw := `{"game_order_id":"1","amount":2,"attach":""` + tc.suffix + `}`
		var req model.RegisterOrder
		err := decodeOrderJSON([]byte(raw), required, &req, "user_id", "area_id", "open_id")
		if (err == nil) != tc.valid {
			t.Errorf("%s: %v", raw, err)
		}
	}
}

func TestDecodeStrict(t *testing.T) {
	cases := []string{
		`{"game_order_id":"1","amount":2,"amount":3,"attach":""}`,
		`{"game_order_id":"1","amount":2}`,
		`{"game_order_id":"1","amount":2,"attach":"","extra":1}`,
		`{"game_order_id":"1","amount":"2","attach":""}`,
	}
	for _, raw := range cases {
		var req model.RegisterOrder
		if err := decodeOrderJSON([]byte(raw), []string{"game_order_id", "amount", "attach"}, &req); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
}
