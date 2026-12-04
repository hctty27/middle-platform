package eventarchive

import ("strings";"testing")
func TestDecodeAndBatchArchive(t *testing.T) {
	raw:=[]byte(`{"id":"0123456789abcdef0123456789abcdef","channel_app_id":42,"event_type":"role_login","env":"test","data":{"event":"role_login"}}`)
	r,err:=decodeRecord(raw);if err!=nil{t.Fatal(err)}
	q,args:=batchSQL([]archiveBatchEntry{{record:r},{record:r}})
	if len(args)!=10||!strings.Contains(q,"(?,?,?,?,?),(?,?,?,?,?)")||!strings.Contains(q,"ON DUPLICATE KEY UPDATE"){t.Fatalf("%s %v",q,args)}
	if _,err:=decodeRecord([]byte(`{"id":"bad","channel_app_id":42,"event_type":"role_login","env":"test","data":{}}`));err==nil{t.Fatal("invalid id accepted")}
}


func TestDatabaseRetryLimit(t *testing.T) {
	for _, tc := range []struct {
		delivered uint64
		want      bool
	}{
		{delivered: 9, want: false},
		{delivered: 10, want: true},
		{delivered: 11, want: true},
	} {
		if got := databaseRetryExhausted(tc.delivered); got != tc.want {
			t.Errorf("databaseRetryExhausted(%d) = %v, want %v", tc.delivered, got, tc.want)
		}
	}
}
