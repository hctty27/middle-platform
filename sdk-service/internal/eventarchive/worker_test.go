package eventarchive

import ("strings";"testing")
func TestDecodeAndBatchArchive(t *testing.T) {
	raw:=[]byte(`{"id":"0123456789abcdef0123456789abcdef","channel_app_id":42,"event_type":"role_login","env":"test","data":{"event":"role_login"}}`)
	r,err:=decodeRecord(raw);if err!=nil{t.Fatal(err)}
	q,args:=batchSQL([]archiveBatchEntry{{record:r},{record:r}})
	if len(args)!=10||!strings.Contains(q,"(?,?,?,?,?),(?,?,?,?,?)")||!strings.Contains(q,"ON DUPLICATE KEY UPDATE"){t.Fatalf("%s %v",q,args)}
	if _,err:=decodeRecord([]byte(`{"id":"bad","channel_app_id":42,"event_type":"role_login","env":"test","data":{}}`));err==nil{t.Fatal("invalid id accepted")}
}
