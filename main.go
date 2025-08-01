package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"k8s.io/client-go/discovery"
	memory "k8s.io/client-go/discovery/cached/memory"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/restmapper"
	"k8s.io/client-go/tools/clientcmd"
)

func main() {
	// Parse configuration
	config := ParseConfig()

	// Create logger with verbosity setting
	logger := NewVerboseLogger(config.Verbose)

	// Build kubeconfig
	kubeconfig := os.Getenv("KUBECONFIG")
	if kubeconfig == "" {
		home, _ := os.UserHomeDir()
		kubeconfig = filepath.Join(home, ".kube", "config")
	}
	cfg, err := clientcmd.BuildConfigFromFlags("", kubeconfig)
	if err != nil {
		fatal(err)
	}
	cfg.Timeout = config.Timeout

	// Create clients
	disco, err := discovery.NewDiscoveryClientForConfig(cfg)
	if err != nil {
		fatal(err)
	}
	dyn, err := dynamic.NewForConfig(cfg)
	if err != nil {
		fatal(err)
	}
	mapper := restmapper.NewDeferredDiscoveryRESTMapper(memory.NewMemCacheClient(disco))

	ctx := context.Background()

	// Parse CLI values
	namespaces := config.Namespaces
	kinds := parseKindStrings(strings.Join(config.Kinds, ","))
	finalizers := config.Finalizers

	needTUI := config.Interactive || len(namespaces) == 0 || len(kinds) == 0 || len(finalizers) == 0

	var cachedResources []ResourceWithFinalizers
	if needTUI {
		logger.Info("Starting interactive mode")
		m := newWizardModel(ctx, dyn, disco, mapper)
		if _, err := tea.NewProgram(m).Run(); err != nil {
			logger.Fatal(err)
		}
		if m.err != nil {
			logger.Fatal(m.err)
		}
		namespaces, kinds, finalizers = m.namespaces, m.kinds, m.finalizers
		cachedResources = m.cachedResources
	}

	if len(finalizers) == 0 {
		logger.Fatal(errors.New("no finalizers specified"))
	}

	// Create Kubernetes client wrapper
	kubeClient := &KubeClient{
		Dynamic: dyn,
		Mapper:  mapper,
		Logger:  logger,
	}

	// Remove finalizers
	logger.Info("Starting finalizer removal process")
	var removed int
	var removeErr error
	
	if needTUI && len(cachedResources) > 0 {
		// Use cached resources for optimized removal
		removed, removeErr = kubeClient.RemoveFinalizersFromCache(ctx, cachedResources, finalizers, config.DryRun)
	} else {
		// Fall back to the original method
		removed, removeErr = kubeClient.RemoveFinalizers(ctx, namespaces, kinds, finalizers, config.DryRun)
	}
	if removeErr != nil {
		logger.Warn("Some errors occurred during finalizer removal: %v", removeErr)
	}

	logger.Printf("Done. Finalizers removed from %d objects.\n", removed)
}
