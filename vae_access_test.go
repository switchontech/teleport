/*
 * Teleport
 * Copyright (C) 2026 Gravitational, Inc.
 *
 * This program is free software: you can redistribute it and/or modify
 * it under the terms of the GNU Affero General Public License as published by
 * the Free Software Foundation, either version 3 of the License, or
 * (at your option) any later version.
 */

package teleport

import (
	"strconv"
	"testing"
	"time"

	"github.com/gravitational/teleport/api/types"
)

func TestVAEAccessTTLMinutes(t *testing.T) {
	for _, tt := range []struct {
		value string
		want  int
		ok    bool
	}{
		{value: "5", want: 5, ok: true},
		{value: "180", want: 180, ok: true},
		{value: "", ok: false},
		{value: "garbage", ok: false},
		{value: "4", ok: false},
		{value: "181", ok: false},
		{value: "05", ok: false},
		{value: "+5", ok: false},
		{value: "5 ", ok: false},
	} {
		minutes, ok := VAEAccessTTLMinutes(map[string][]string{VAEAccessTTLAnnotationKey: {tt.value}})
		if ok != tt.ok || minutes != tt.want {
			t.Errorf("VAEAccessTTLMinutes(%q) = (%d, %t), want (%d, %t)", tt.value, minutes, ok, tt.want, tt.ok)
		}
		if got := IsVAEAppAccessRequest([]string{VAEAppAccessRequestRole}, map[string][]string{
			VAEAccessWorkflowAnnotationKey: {VAEAccessWorkflowAnnotationValue},
			VAEAccessTTLAnnotationKey:      {tt.value},
		}); got != tt.ok {
			t.Errorf("IsVAEAppAccessRequest(%q) = %t, want %t", tt.value, got, tt.ok)
		}
	}
}

func TestIsValidVAEAppAccessGrant(t *testing.T) {
	created := time.Date(2026, time.December, 3, 12, 0, 0, 0, time.UTC)
	newGrant := func(ttlMinutes, duration int, reason string) types.AccessRequest {
		req, err := types.NewAccessRequestWithResources("test-grant", "vae-user", []string{VAEAppAccessRequestRole}, []types.ResourceAccessID{{
			Id: types.ResourceID{ClusterName: "root", Kind: types.KindApp, Name: "plant-app"},
		}})
		if err != nil {
			t.Fatal(err)
		}
		if err := req.SetState(types.RequestState_APPROVED); err != nil {
			t.Fatal(err)
		}
		req.SetSystemAnnotations(map[string][]string{
			VAEAccessWorkflowAnnotationKey: {VAEAccessWorkflowAnnotationValue},
			VAEAccessTTLAnnotationKey:      {strconv.Itoa(ttlMinutes)},
		})
		req.SetRequestReason(reason)
		req.SetCreationTime(created)
		expires := created.Add(time.Duration(duration) * time.Minute)
		req.SetAssumeStartTime(created)
		req.SetAccessExpiry(expires)
		req.SetExpiry(expires)
		req.SetMaxDuration(expires)
		req.SetSessionTLL(expires)
		return req
	}

	for _, minutes := range []int{5, 180} {
		grant := newGrant(minutes, minutes, "scheduled maintenance")
		if !IsValidVAEAppAccessGrant(grant) {
			t.Fatalf("valid %d-minute VAE grant was rejected", minutes)
		}
		if !IsActiveVAEAppAccessGrant(grant, created) {
			t.Fatalf("valid %d-minute VAE grant was rejected at its start time", minutes)
		}
	}
	if IsActiveVAEAppAccessGrant(newGrant(5, 5, "scheduled maintenance"), created.Add(-time.Nanosecond)) {
		t.Fatal("future VAE grant was accepted")
	}
	if IsValidVAEAppAccessGrant(newGrant(5, 180, "scheduled maintenance")) {
		t.Fatal("5-minute VAE grant with a three-hour expiry was accepted")
	}
	if IsValidVAEAppAccessGrant(newGrant(5, 5, " \t")) {
		t.Fatal("VAE grant without a reason was accepted")
	}
}
