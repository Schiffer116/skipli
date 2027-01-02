package main

import (
	"crypto/tls"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Schiffer116/skipli/api/internal/workload"
)

func TestStandInAnswersAfterDelay(t *testing.T) {
	settings, err := workload.Load("small", `users=1`, `databaseDelays=[{"share":1,"value":60}]`)
	if err != nil {
		t.Fatal(err)
	}
	aws, err := startStandIn(1)
	if err != nil {
		t.Fatal(err)
	}
	defer aws.close()
	aws.reset(workload.New(settings))

	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	request, _ := http.NewRequest("POST", "https://"+aws.address, strings.NewReader(`{"Key":{"PK":{"S":"none"},"SK":{"S":"none"}}}`))
	request.Header.Set("X-Amz-Target", "DynamoDB_20120810.GetItem")
	begun := time.Now()
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if took := time.Since(begun); response.StatusCode != 200 || took < 60*time.Millisecond {
		t.Errorf("answered %d after %s, want 200 after 60ms", response.StatusCode, took)
	}
}
