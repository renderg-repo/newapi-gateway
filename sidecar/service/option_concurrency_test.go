package service

import (
	"fmt"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
)

func TestOptionReadsSafeUnderConcurrentWrites(t *testing.T) {
	common.OptionMapRWMutex.Lock()
	origMap := common.OptionMap
	common.OptionMap = map[string]string{
		"CaptchaEnabled":     "true",
		"SmsAccessKeyId":     "ak-0",
		"SmsAccessKeySecret": "sk-0",
		"SmsSignName":        "sign-0",
		"SmsTemplateCode":    "tpl-0",
		"SmsTemplateVar":     "code",
	}
	common.OptionMapRWMutex.Unlock()

	defer func() {
		common.OptionMapRWMutex.Lock()
		common.OptionMap = origMap
		common.OptionMapRWMutex.Unlock()
	}()

	const workers = 8
	const iterations = 500

	var wg sync.WaitGroup
	// Concurrent writer simulating SyncOptions / admin option updates
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < iterations; i++ {
			v := fmt.Sprintf("%d", i)
			common.OptionMapRWMutex.Lock()
			common.OptionMap["CaptchaEnabled"] = "true"
			common.OptionMap["SmsAccessKeyId"] = "ak-" + v
			common.OptionMap["SmsAccessKeySecret"] = "sk-" + v
			common.OptionMap["SmsSignName"] = "sign-" + v
			common.OptionMap["SmsTemplateCode"] = "tpl-" + v
			common.OptionMap["ModelRecommendations"] = "[]"
			common.OptionMapRWMutex.Unlock()
		}
	}()

	// Concurrent readers simulating SMS & recommendation requests
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				_ = GetOption("CaptchaEnabled")
				_ = GetOption("ModelRecommendations")
				snap := getSMSOptionSnapshot()
				// AccessKeyId and AccessKeySecret must be from the same atomic write generation
				if len(snap.accessKeyId) > 3 && len(snap.accessSecret) > 3 {
					if snap.accessKeyId[3:] != snap.accessSecret[3:] {
						t.Errorf("inconsistent sms option snapshot: ak=%s sk=%s", snap.accessKeyId, snap.accessSecret)
						return
					}
				}
			}
		}()
	}

	wg.Wait()
}

func TestGetOptionHandlesNilMap(t *testing.T) {
	common.OptionMapRWMutex.Lock()
	origMap := common.OptionMap
	common.OptionMap = nil
	common.OptionMapRWMutex.Unlock()

	defer func() {
		common.OptionMapRWMutex.Lock()
		common.OptionMap = origMap
		common.OptionMapRWMutex.Unlock()
	}()

	if got := GetOption("CaptchaEnabled"); got != "" {
		t.Fatalf("expected empty string on nil OptionMap, got %q", got)
	}
	snap := getSMSOptionSnapshot()
	if snap != (smsOptionSnapshot{}) {
		t.Fatalf("expected zero snapshot on nil OptionMap, got %+v", snap)
	}
}
