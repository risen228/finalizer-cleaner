package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/discovery"
	memory "k8s.io/client-go/discovery/cached/memory"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/restmapper"
	"k8s.io/client-go/tools/clientcmd"
)

// KubeClient wraps Kubernetes client utilities
type KubeClient struct {
	Dynamic dynamic.Interface
	Mapper  meta.RESTMapper
	Logger  *Logger
}

// NewKubeClient creates a new Kubernetes client
func NewKubeClient(config *Config) (*KubeClient, error) {
	kubeconfig := os.Getenv("KUBECONFIG")
	if kubeconfig == "" {
		home, _ := os.UserHomeDir()
		kubeconfig = filepath.Join(home, ".kube", "config")
	}

	cfg, err := clientcmd.BuildConfigFromFlags("", kubeconfig)
	if err != nil {
		return nil, err
	}
	cfg.Timeout = config.Timeout

	dyn, err := dynamic.NewForConfig(cfg)
	if err != nil {
		return nil, err
	}

	disco, err := discovery.NewDiscoveryClientForConfig(cfg)
	if err != nil {
		return nil, err
	}

	mapper := restmapper.NewDeferredDiscoveryRESTMapper(memory.NewMemCacheClient(disco))

	return &KubeClient{
		Dynamic: dyn,
		Mapper:  mapper,
	}, nil
}

// RemoveFinalizers removes the specified finalizers from resources
func (kc *KubeClient) RemoveFinalizers(ctx context.Context, namespaces []string, kinds []schema.GroupVersionKind, finalizers []string, dryRun bool) (int, error) {
	removed := 0
	var lastErr error

	for _, gvk := range kinds {
		gvr, err := gvrFor(kc.Mapper, gvk)
		if err != nil {
			kc.Logger.Warn("Failed to get GVR for %v: %v", gvk, err)
			lastErr = err
			continue
		}

		// Check if resource is cluster-scoped
		if isClusterScoped(gvk) {
			// Handle cluster-scoped resources
			res := kc.Dynamic.Resource(gvr)
			list, err := res.List(ctx, metav1.ListOptions{})
			if err != nil {
				kc.Logger.Warn("Failed to list cluster-scoped %s: %v", gvr.String(), err)
				lastErr = err
				continue
			}

			kc.Logger.Info("Processing %d cluster-scoped %s resources", len(list.Items), gvr.Resource)

			for i := range list.Items {
				obj := &list.Items[i]
				mods := filterFinalizers(obj.GetFinalizers(), finalizers)
				if mods == nil {
					continue
				}

				if dryRun {
					kc.Logger.Printf("[dry-run] Would remove %v from cluster-scoped %s/%s\n", mods, gvr.Resource, obj.GetName())
					removed++
					continue
				}

				patch := buildPatch(mods, obj.GetFinalizers())
				if err := patchObject(ctx, res, obj.GetName(), patch); err != nil {
					kc.Logger.Error("Failed to patch cluster-scoped %s/%s: %v", gvr.Resource, obj.GetName(), err)
					lastErr = err
					continue
				}

				removed++
				kc.Logger.Printf("Removed %v from cluster-scoped %s/%s\n", mods, gvr.Resource, obj.GetName())
			}
		} else {
			// Handle namespace-scoped resources
			for _, ns := range namespaceList(ctx, kc.Dynamic, namespaces) {
				res := kc.Dynamic.Resource(gvr).Namespace(ns)
				list, err := res.List(ctx, metav1.ListOptions{})
				if err != nil {
					kc.Logger.Warn("Failed to list %s in namespace %s: %v", gvr.String(), ns, err)
					lastErr = err
					continue
				}

				kc.Logger.Info("Processing %d %s resources in namespace %s", len(list.Items), gvr.Resource, ns)

				for i := range list.Items {
					obj := &list.Items[i]
					mods := filterFinalizers(obj.GetFinalizers(), finalizers)
					if mods == nil {
						continue
					}

					if dryRun {
						kc.Logger.Printf("[dry-run] Would remove %v from %s/%s in namespace %s\n", mods, gvr.Resource, obj.GetName(), ns)
						removed++
						continue
					}

					patch := buildPatch(mods, obj.GetFinalizers())
					if err := patchObject(ctx, res, obj.GetName(), patch); err != nil {
						kc.Logger.Error("Failed to patch %s/%s: %v", gvr.Resource, obj.GetName(), err)
						lastErr = err
						continue
					}

					removed++
					kc.Logger.Printf("Removed %v from %s/%s in namespace %s\n", mods, gvr.Resource, obj.GetName(), ns)
				}
			}
		}
	}

	return removed, lastErr
}

// RemoveFinalizersFromCache removes finalizers using cached resource information for optimization
func (kc *KubeClient) RemoveFinalizersFromCache(ctx context.Context, cachedResources []ResourceWithFinalizers, finalizers []string, dryRun bool) (int, error) {
	removed := 0
	var lastErr error

	// Filter cached resources to only those with the selected finalizers
	relevantResources := make([]ResourceWithFinalizers, 0)
	for _, cached := range cachedResources {
		if resourceHasAnyFinalizer(cached.Finalizers, finalizers) {
			relevantResources = append(relevantResources, cached)
		}
	}

	kc.Logger.Info("Processing %d resources with selected finalizers (from cache)", len(relevantResources))

	for _, cached := range relevantResources {
		// Determine which finalizers to remove from this resource
		toRemove := filterFinalizers(cached.Finalizers, finalizers)
		if len(toRemove) == 0 {
			continue
		}

		if dryRun {
			resourceDesc := cached.Name
			if cached.Namespace != "" {
				resourceDesc = fmt.Sprintf("%s in namespace %s", cached.Name, cached.Namespace)
			}
			kc.Logger.Printf("[dry-run] Would remove %v from %s/%s\n", toRemove, cached.GVR.Resource, resourceDesc)
			removed++
			continue
		}

		// Build the patch
		patch := buildPatch(toRemove, cached.Finalizers)

		// Apply the patch
		var res dynamic.ResourceInterface
		if cached.Namespace == "" {
			// Cluster-scoped resource
			res = kc.Dynamic.Resource(cached.GVR)
		} else {
			// Namespace-scoped resource
			res = kc.Dynamic.Resource(cached.GVR).Namespace(cached.Namespace)
		}

		if err := patchObject(ctx, res, cached.Name, patch); err != nil {
			resourceDesc := cached.Name
			if cached.Namespace != "" {
				resourceDesc = fmt.Sprintf("%s in namespace %s", cached.Name, cached.Namespace)
			}
			kc.Logger.Error("Failed to patch %s/%s: %v", cached.GVR.Resource, resourceDesc, err)
			lastErr = err
			continue
		}

		removed++
		resourceDesc := cached.Name
		if cached.Namespace != "" {
			resourceDesc = fmt.Sprintf("%s in namespace %s", cached.Name, cached.Namespace)
		}
		kc.Logger.Printf("Removed %v from %s/%s\n", toRemove, cached.GVR.Resource, resourceDesc)
	}

	return removed, lastErr
}

// resourceHasAnyFinalizer checks if a resource has any of the specified finalizers
func resourceHasAnyFinalizer(resourceFinalizers, targetFinalizers []string) bool {
	targetSet := make(map[string]struct{})
	for _, f := range targetFinalizers {
		targetSet[f] = struct{}{}
	}
	
	for _, f := range resourceFinalizers {
		if _, exists := targetSet[f]; exists {
			return true
		}
	}
	return false
}

// namespaceList returns the list of namespaces to process
func namespaceList(ctx context.Context, dyn dynamic.Interface, chosen []string) []string {
	if len(chosen) > 0 {
		return chosen
	}
	list, err := dyn.Resource(schema.GroupVersionResource{Version: "v1", Resource: "namespaces"}).List(ctx, metav1.ListOptions{})
	if err != nil {
		return []string{}
	}
	out := make([]string, len(list.Items))
	for i, ns := range list.Items {
		out[i] = ns.GetName()
	}
	return out
}

// filterFinalizers returns the finalizers to remove from the existing list
func filterFinalizers(existing, filter []string) []string {
	if len(existing) == 0 {
		return nil
	}
	if len(filter) == 0 {
		return existing
	}
	set := map[string]struct{}{}
	for _, f := range filter {
		set[f] = struct{}{}
	}
	var toRemove []string
	for _, f := range existing {
		if _, ok := set[f]; ok {
			toRemove = append(toRemove, f)
		}
	}
	return toRemove
}

// buildPatch creates a JSON patch to remove finalizers
func buildPatch(remove, original []string) []byte {
	ops := make([]map[string]any, 0, len(remove))
	for _, r := range remove {
		if idx := indexOf(original, r); idx >= 0 {
			ops = append(ops, map[string]any{"op": "remove", "path": fmt.Sprintf("/metadata/finalizers/%d", idx)})
		}
	}
	b, _ := json.Marshal(ops)
	return b
}

// indexOf returns the index of a string in a slice
func indexOf(arr []string, s string) int {
	for i, v := range arr {
		if v == s {
			return i
		}
	}
	return -1
}

// patchObject applies a JSON patch to an object
func patchObject(ctx context.Context, res dynamic.ResourceInterface, name string, patch []byte) error {
	_, err := res.Patch(ctx, name, types.JSONPatchType, patch, metav1.PatchOptions{})
	return err
}

// gvrFor converts a GVK to GVR using the REST mapper
func gvrFor(mapper meta.RESTMapper, gvk schema.GroupVersionKind) (schema.GroupVersionResource, error) {
	m, err := mapper.RESTMapping(gvk.GroupKind(), gvk.Version)
	if err != nil {
		return schema.GroupVersionResource{}, err
	}
	return m.Resource, nil
}

// isClusterScoped returns true if the resource is cluster-scoped
func isClusterScoped(gvk schema.GroupVersionKind) bool {
	clusterScopedResources := map[string]bool{
		"v1/PersistentVolume":                             true,
		"v1/Namespace":                                    true,
		"rbac.authorization.k8s.io/v1/ClusterRole":        true,
		"rbac.authorization.k8s.io/v1/ClusterRoleBinding": true,
	}

	key := fmt.Sprintf("%s/%s", gvk.Group, gvk.Version)
	if gvk.Group == "" {
		key = gvk.Version
	}
	key = fmt.Sprintf("%s/%s", key, gvk.Kind)

	return clusterScopedResources[key]
}
