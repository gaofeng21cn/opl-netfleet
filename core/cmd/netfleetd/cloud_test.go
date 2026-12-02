package main

import (
	"testing"
)

func TestCloudCLIStdinParsing(t *testing.T) {
	rawReq, err := parseEnrollStdin("hdr.payload.sig")
	if err != nil || rawReq.GrantToken != "hdr.payload.sig" {
		t.Fatalf("unexpected raw grant parse: req=%+v err=%v", rawReq, err)
	}
	jsonReq, err := parseEnrollStdin(`{"origin":"https://netfleet.example.test","grant_token":"tok1","site_id":"lab","name":"Lab"}`)
	if err != nil || jsonReq.Origin != "https://netfleet.example.test" || jsonReq.GrantToken != "tok1" || jsonReq.SiteID != "lab" {
		t.Fatalf("unexpected json grant parse: req=%+v err=%v", jsonReq, err)
	}
	if _, err := parseEnrollStdin(`{bad`); err == nil {
		t.Fatal("expected error on invalid json")
	}

	bindReq, err := parseBindStdin("devtok-123")
	if err != nil || bindReq.DeviceToken != "devtok-123" {
		t.Fatalf("unexpected raw bind parse: req=%+v err=%v", bindReq, err)
	}
}
