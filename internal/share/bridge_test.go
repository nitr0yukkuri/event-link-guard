package share

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

type transport func(*http.Request)(*http.Response,error)
func(f transport)RoundTrip(r *http.Request)(*http.Response,error){return f(r)}
const guild="123456789012345678"
const channel="123456789012345679"

func TestBridge(t *testing.T){
	token:=strings.Repeat("x",43)
	b,err:=New("https://share.example.net/share",token,guild,channel,map[string]bool{channel:true})
	if err!=nil{t.Fatal(err)}
	if len(b.Candidates(guild,"123456789012345680","https://events.example.net/event"))!=0{t.Fatal("unexpected channel")}
	p:=b.Candidates(guild,channel,"private message https://events.example.net/event https://events.example.net/event https://events.example.net/private/x https://events.example.net/e?token=secret")
	if len(p)!=1{t.Fatalf("candidate count: %d",len(p))}
	b.client.Transport=transport(func(r *http.Request)(*http.Response,error){
		if r.URL.String()!="https://share.example.net/share"||r.Header.Get("Authorization")!="Bearer "+token{t.Fatal("unexpected destination")}
		var fields map[string]string
		if err:=json.NewDecoder(r.Body).Decode(&fields);err!=nil{t.Fatal(err)}
		if len(fields)!=3||fields["url"]!=p[0].URL||fields["guild_id"]!=guild||fields["channel_id"]!=channel{t.Fatal("unexpected payload")}
		return &http.Response{StatusCode:200,Body:io.NopCloser(strings.NewReader("{}")),Header:make(http.Header)},nil
	})
	if err:=b.Send(context.Background(),p[0]);err!=nil{t.Fatal(err)}
	if _,err:=New("https://share.example.net/share",token,guild,channel,map[string]bool{});err==nil{t.Fatal("unmonitored channel accepted")}
}
