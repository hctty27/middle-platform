package eventarchive
import ("testing";"encoding/json")
func TestPolicy(t *testing.T) {
	for _,tc:=range []struct{raw string;save,bad bool}{
		{"",false,false},
		{`{"enabled":true,"mode":"selected","eventTypes":["role_login"]}`,true,false},
		{`{"enabled":true,"mode":"selected","eventTypes":[]}`,false,false},
		{`{"enabled":true,"mode":"all","eventTypes":[]}`,true,false},
		{`{"enabled":false,"mode":"all","eventTypes":[]}`,false,false},
		{`{"enabled":true,"mode":"selected","eventTypes":["pay","pay"]}`,false,true},
		{`null`,false,true},
	} { p,err:=Parse(json.RawMessage(tc.raw));if (err!=nil)!=tc.bad||p.Saves("role_login")!=tc.save{t.Fatalf("%s: %+v %v",tc.raw,p,err)} }
}
