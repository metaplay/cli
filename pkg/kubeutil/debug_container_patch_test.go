/*
 * Copyright Metaplay. Licensed under the Apache-2.0 license.
 */

package kubeutil

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

// The debug container is added with a patch of the ephemeralcontainers subresource, so a
// concurrent change to the pod cannot make it fail with a conflict, and earlier debug
// containers are kept.
func TestAddEphemeralContainerPatchesSubresource(t *testing.T) {
	ctx := context.Background()
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "service-0", Namespace: "ns", ResourceVersion: "1"},
		Spec: corev1.PodSpec{
			Containers:          []corev1.Container{{Name: "shard-server", Image: "game:1"}},
			EphemeralContainers: []corev1.EphemeralContainer{{EphemeralContainerCommon: corev1.EphemeralContainerCommon{Name: "debugger-old", Image: "dbg"}}},
		},
	}
	client := fake.NewClientset(pod.DeepCopy())

	container := corev1.EphemeralContainer{EphemeralContainerCommon: corev1.EphemeralContainerCommon{Name: "debugger-new", Image: "dbg"}}
	if err := addEphemeralContainer(ctx, client.CoreV1().Pods("ns"), pod, container); err != nil {
		t.Fatalf("addEphemeralContainer: %v", err)
	}

	var patch k8stesting.PatchAction
	for _, action := range client.Actions() {
		if action.GetVerb() == "update" {
			t.Errorf("want only a patch, got an update of %q", action.GetSubresource())
		}
		if p, ok := action.(k8stesting.PatchAction); ok {
			patch = p
		}
	}
	if patch == nil {
		t.Fatal("want a patch of the pod, got none")
	}
	if patch.GetSubresource() != "ephemeralcontainers" || patch.GetPatchType() != types.StrategicMergePatchType {
		t.Errorf("patch of %q with %q, want a strategic merge patch of 'ephemeralcontainers'", patch.GetSubresource(), patch.GetPatchType())
	}

	got, err := client.CoreV1().Pods("ns").Get(ctx, "service-0", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, c := range got.Spec.EphemeralContainers {
		names = append(names, c.Name)
	}
	if len(names) != 2 || names[0] != "debugger-old" || names[1] != "debugger-new" {
		t.Errorf("ephemeral containers = %v, want [debugger-old debugger-new]", names)
	}
}
