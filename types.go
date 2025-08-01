package main

import (
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// ResourceWithFinalizers represents a cached resource with its finalizers
type ResourceWithFinalizers struct {
	GVR        schema.GroupVersionResource
	Namespace  string // empty for cluster-scoped resources
	Name       string
	Object     *unstructured.Unstructured
	Finalizers []string
}