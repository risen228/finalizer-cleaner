package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/progress"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/dynamic"
)

// Simple item for selection lists
type selectItem struct {
	name     string
	selected bool
}

// Simple list model for multi-select
type selectModel struct {
	title    string
	items    []selectItem
	cursor   int
	viewport int // scroll offset
	height   int // terminal height available for items
	next     func([]string) tea.Msg
}

// Messages to advance wizard
type (
	nextNamespacesMsg    []string
	nextKindsMsg         []schema.GroupVersionKind
	nextFinalizersMsg    []string
	doneMsg              struct{}
	namespacesLoadedMsg  []string
	kindsLoadedMsg       []string
	finalizersLoadedMsg  []string
	loadingFinalizersMsg struct{}
	progressUpdateMsg    struct {
		current int
		total   int
		message string
	}
	scanCompleteMsg struct {
		finalizers      []string
		cachedResources []ResourceWithFinalizers
	}
	scanStepMsg struct {
		gvkIndex        int
		namespaceIndex  int
		stepResources   []ResourceWithFinalizers
		stepFinalizers  []string
	}
)

// wizardModel is the root model for the TUI wizard
type wizardModel struct {
	ctx    context.Context
	dyn    dynamic.Interface
	disco  *discovery.DiscoveryClient
	mapper meta.RESTMapper

	// selections gathered
	namespaces []string
	kinds      []schema.GroupVersionKind
	finalizers []string

	// child model currently displayed
	child tea.Model

	// loading state
	loadingFinalizers bool
	progress          progress.Model
	progressCurrent   int
	progressTotal     int
	progressMessage   string

	// cached resources for optimization
	cachedResources []ResourceWithFinalizers

	// scanning state
	scanningKindIndex     int
	scanningNamespaceIndex int
	totalScanSteps        int
	finalizerSet          map[string]struct{}

	// error handling
	err error
}

// newSelectModel creates a new simple select model
func newSelectModel(items []string, title string, next func([]string) tea.Msg) *selectModel {
	selectItems := make([]selectItem, len(items)+1)
	selectItems[0] = selectItem{name: "[ Select All ]", selected: false}
	for i, item := range items {
		selectItems[i+1] = selectItem{name: item, selected: false}
	}
	return &selectModel{
		title:    title,
		items:    selectItems,
		cursor:   0,
		viewport: 0,
		height:   15, // default height, will be updated on window size
		next:     next,
	}
}

func (m *selectModel) Init() tea.Cmd { return nil }

func (m *selectModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		// Reserve space for title (2 lines) + instructions (2 lines) + some padding
		m.height = msg.Height - 6
		if m.height < 5 {
			m.height = 5
		}
		return m, nil
	case tea.KeyMsg:
		switch msg.String() {
		case "q", "ctrl+c":
			return m, tea.Quit
		case "up", "k":
			if m.cursor > 0 {
				m.cursor--
				// Scroll up if cursor goes above viewport
				if m.cursor < m.viewport {
					m.viewport = m.cursor
				}
			}
		case "down", "j":
			if m.cursor < len(m.items)-1 {
				m.cursor++
				// Scroll down if cursor goes below viewport
				if m.cursor >= m.viewport+m.height {
					m.viewport = m.cursor - m.height + 1
				}
			}
		case " ":
			if m.cursor == 0 {
				// Toggle all
				allSelected := true
				for i := 1; i < len(m.items); i++ {
					if !m.items[i].selected {
						allSelected = false
						break
					}
				}
				for i := 1; i < len(m.items); i++ {
					m.items[i].selected = !allSelected
				}
				m.items[0].selected = !allSelected
			} else {
				m.items[m.cursor].selected = !m.items[m.cursor].selected
				// Update "Select All" state
				allSelected := true
				for i := 1; i < len(m.items); i++ {
					if !m.items[i].selected {
						allSelected = false
						break
					}
				}
				m.items[0].selected = allSelected
			}
		case "enter":
			// collect selected items (excluding "Select All")
			var selected []string
			for i := 1; i < len(m.items); i++ {
				if m.items[i].selected {
					selected = append(selected, m.items[i].name)
				}
			}
			return m, func() tea.Msg { return m.next(selected) }
		}
	}
	return m, nil
}

func (m *selectModel) View() string {
	titleStyle := lipgloss.NewStyle().
		Foreground(lipgloss.Color("205")).
		Background(lipgloss.Color("57")).
		Bold(true).
		Padding(0, 1)
	s := fmt.Sprintf("%s\n\n", titleStyle.Render(m.title))

	// Calculate visible range
	start := m.viewport
	end := start + m.height
	if end > len(m.items) {
		end = len(m.items)
	}

	// Show scroll indicator at top if there are items above
	if start > 0 {
		s += lipgloss.NewStyle().Faint(true).Render("  ↑ more items above\n")
	}

	// Show visible items
	for i := start; i < end; i++ {
		cursor := " "
		if m.cursor == i {
			cursor = ">"
		}

		checked := " "
		if m.items[i].selected {
			checked = "x"
		}

		name := m.items[i].name
		if i == 0 { // "Select All" option
			name = lipgloss.NewStyle().Italic(true).Render(name)
		}

		s += fmt.Sprintf("%s [%s] %s\n", cursor, checked, name)
	}

	// Show scroll indicator at bottom if there are items below
	if end < len(m.items) {
		s += lipgloss.NewStyle().Faint(true).Render("  ↓ more items below\n")
	}

	s += "\n"

	// Show current position info
	totalItems := len(m.items) - 1 // excluding "Select All"
	selectedCount := 0
	for i := 1; i < len(m.items); i++ {
		if m.items[i].selected {
			selectedCount++
		}
	}

	statusLine := fmt.Sprintf("Selected: %d/%d", selectedCount, totalItems)
	if len(m.items) > m.height {
		statusLine += fmt.Sprintf(" • View: %d-%d of %d", start+1, end, len(m.items))
	}
	s += lipgloss.NewStyle().Faint(true).Render(statusLine) + "\n"

	s += lipgloss.NewStyle().Faint(true).Render("↑/↓: navigate • space: toggle • enter: confirm • q: quit")

	return s
}

// isClusterScopedGVK returns true if the resource is cluster-scoped (same logic as kubernetes.go)
func isClusterScopedGVK(gvk schema.GroupVersionKind) bool {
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

// wizardModel methods
func (m wizardModel) Init() tea.Cmd {
	return func() tea.Msg {
		nss := namespaceList(m.ctx, m.dyn, nil)
		return namespacesLoadedMsg(nss)
	}
}

// Initialize wizard with progress bar
func newWizardModel(ctx context.Context, dyn dynamic.Interface, disco *discovery.DiscoveryClient, mapper meta.RESTMapper) *wizardModel {
	p := progress.New(
		progress.WithDefaultGradient(),
		progress.WithWidth(60),
		progress.WithoutPercentage(),
	)
	return &wizardModel{
		ctx:      ctx,
		dyn:      dyn,
		disco:    disco,
		mapper:   mapper,
		progress: p,
	}
}

func (m *wizardModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyMsg:
		switch msg.String() {
		case "q", "ctrl+c":
			return m, tea.Quit
		}
	case tea.WindowSizeMsg:
		// Forward window size to child if it exists
		if m.child != nil {
			var cmd tea.Cmd
			m.child, cmd = m.child.Update(msg)
			return m, cmd
		}
	case namespacesLoadedMsg:
		if len(msg) == 0 {
			m.err = errors.New("no namespaces found")
			return m, tea.Quit
		}
		m.child = newSelectModel(msg, "Select Namespaces", func(sel []string) tea.Msg {
			if len(sel) == 0 {
				sel = msg
			}
			return nextNamespacesMsg(sel)
		})
		return m, nil
	case kindsLoadedMsg:
		m.child = newSelectModel(msg, "Select Resource Kinds", func(sel []string) tea.Msg {
			gvk := parseKindStrings(strings.Join(sel, ","))
			if len(gvk) == 0 {
				gvk = parseKindStrings(strings.Join(msg, ","))
			}
			return nextKindsMsg(gvk)
		})
		return m, nil
	case scanCompleteMsg:
		m.loadingFinalizers = false
		m.cachedResources = msg.cachedResources
		m.child = newSelectModel(msg.finalizers, "Select Finalizers to remove", func(sel []string) tea.Msg {
			if len(sel) == 0 {
				sel = msg.finalizers
			}
			return nextFinalizersMsg(sel)
		})
		return m, nil
	case finalizersLoadedMsg:
		m.loadingFinalizers = false
		m.child = newSelectModel(msg, "Select Finalizers to remove", func(sel []string) tea.Msg {
			if len(sel) == 0 {
				sel = msg
			}
			return nextFinalizersMsg(sel)
		})
		return m, nil
	case nextNamespacesMsg:
		m.namespaces = msg
		return m, func() tea.Msg {
			// Namespace-scoped resources that typically have finalizers
			namespacedKinds := []string{
				"v1/Pod",
				"v1/Service",
				"v1/PersistentVolumeClaim",
				"v1/Secret",
				"v1/ConfigMap",
				"apps/v1/Deployment",
				"apps/v1/ReplicaSet",
				"apps/v1/StatefulSet",
				"apps/v1/DaemonSet",
				"batch/v1/Job",
				"batch/v1/CronJob",
				"networking.k8s.io/v1/Ingress",
				"networking.k8s.io/v1/NetworkPolicy",
				"rbac.authorization.k8s.io/v1/Role",
				"rbac.authorization.k8s.io/v1/RoleBinding",
				"policy/v1/PodDisruptionBudget",
				"autoscaling/v2/HorizontalPodAutoscaler",
			}

			// Cluster-scoped resources (only if "all namespaces" is selected)
			clusterKinds := []string{
				"v1/PersistentVolume",
				"v1/Namespace",
				"rbac.authorization.k8s.io/v1/ClusterRole",
				"rbac.authorization.k8s.io/v1/ClusterRoleBinding",
			}

			// Include cluster resources only if all namespaces are selected
			allKinds := namespacedKinds
			allNamespaces := len(m.namespaces) > 1 // More than one namespace suggests "all" was selected
			if allNamespaces {
				allKinds = append(allKinds, clusterKinds...)
			}

			// Convert to Group/Version/Kind format
			opts := make([]string, len(allKinds))
			for i, kind := range allKinds {
				parts := strings.Split(kind, "/")
				if len(parts) == 2 {
					// v1/Pod -> /v1/Pod
					opts[i] = fmt.Sprintf("/%s", kind)
				} else {
					// apps/v1/Deployment -> apps/v1/Deployment
					opts[i] = kind
				}
			}
			return kindsLoadedMsg(opts)
		}
	case nextKindsMsg:
		m.kinds = msg
		return m, func() tea.Msg {
			return loadingFinalizersMsg{}
		}
	case progressUpdateMsg:
		m.progressCurrent = msg.current
		m.progressTotal = msg.total
		m.progressMessage = msg.message
		if msg.total > 0 {
			percent := float64(msg.current) / float64(msg.total)
			return m, m.progress.SetPercent(percent)
		}
		return m, nil
	case loadingFinalizersMsg:
		m.loadingFinalizers = true
		m.child = nil // Clear the child model to show loading indicator
		m.cachedResources = nil // Clear previous cache
		
		// Initialize scanning state
		m.scanningKindIndex = 0
		m.scanningNamespaceIndex = 0
		m.finalizerSet = make(map[string]struct{})
		
		// Calculate total scan steps
		m.totalScanSteps = 0
		for _, gvk := range m.kinds {
			if isClusterScopedGVK(gvk) {
				m.totalScanSteps++
			} else {
				m.totalScanSteps += len(m.namespaces)
			}
		}
		
		return m, m.startNextScanStep
	case scanStepMsg:
		// Add resources and finalizers from this step
		m.cachedResources = append(m.cachedResources, msg.stepResources...)
		for _, f := range msg.stepFinalizers {
			m.finalizerSet[f] = struct{}{}
		}
		
		// Update scanning state
		m.scanningKindIndex = msg.gvkIndex
		m.scanningNamespaceIndex = msg.namespaceIndex
		
		// Calculate current progress
		currentStep := 0
		for i := 0; i < msg.gvkIndex; i++ {
			if isClusterScopedGVK(m.kinds[i]) {
				currentStep++
			} else {
				currentStep += len(m.namespaces)
			}
		}
		if msg.gvkIndex < len(m.kinds) && !isClusterScopedGVK(m.kinds[msg.gvkIndex]) {
			currentStep += msg.namespaceIndex
		}
		
		// Update progress
		cmd := m.progress.SetPercent(float64(currentStep) / float64(m.totalScanSteps))
		m.progressCurrent = currentStep
		m.progressTotal = m.totalScanSteps
		
		// Continue scanning or finish
		if msg.gvkIndex >= len(m.kinds) {
			// Scanning complete
			opts := make([]string, 0, len(m.finalizerSet))
			for f := range m.finalizerSet {
				opts = append(opts, f)
			}
			return m, tea.Batch(cmd, func() tea.Msg {
				return scanCompleteMsg{
					finalizers:      opts,
					cachedResources: m.cachedResources,
				}
			})
		}
		
		return m, tea.Batch(cmd, m.startNextScanStep)
	case nextFinalizersMsg:
		m.finalizers = msg
		return m, func() tea.Msg { return doneMsg{} }
	case doneMsg:
		return m, tea.Quit
	case error:
		m.err = msg
		return m, tea.Quit
	}

	// delegate to child
	if m.child != nil {
		var cmd tea.Cmd
		m.child, cmd = m.child.Update(msg)
		return m, cmd
	}
	return m, nil
}

// startNextScanStep starts the next scanning step and returns a command
func (m *wizardModel) startNextScanStep() tea.Msg {
	// Check if we're done scanning
	if m.scanningKindIndex >= len(m.kinds) {
		// All done - this shouldn't happen here, but safety check
		opts := make([]string, 0, len(m.finalizerSet))
		for f := range m.finalizerSet {
			opts = append(opts, f)
		}
		return scanCompleteMsg{
			finalizers:      opts,
			cachedResources: m.cachedResources,
		}
	}

	gvk := m.kinds[m.scanningKindIndex]
	gvr, err := gvrFor(m.mapper, gvk)
	if err != nil {
		// Skip this GVK and move to next
		m.scanningKindIndex++
		m.scanningNamespaceIndex = 0
		return m.startNextScanStep()
	}

	var stepResources []ResourceWithFinalizers
	var stepFinalizers []string
	var progressMessage string

	if isClusterScopedGVK(gvk) {
		// Handle cluster-scoped resources
		progressMessage = fmt.Sprintf("Scanning cluster-scoped %s resources", gvr.Resource)
		
		res := m.dyn.Resource(gvr)
		list, err := res.List(m.ctx, metav1.ListOptions{})
		if err == nil && list != nil {
			for _, item := range list.Items {
				finalizers := item.GetFinalizers()
				if len(finalizers) > 0 {
					stepResources = append(stepResources, ResourceWithFinalizers{
						GVR:        gvr,
						Namespace:  "", // cluster-scoped
						Name:       item.GetName(),
						Object:     &item,
						Finalizers: finalizers,
					})
					stepFinalizers = append(stepFinalizers, finalizers...)
				}
			}
		}
		
		// Move to next GVK
		nextGvkIndex := m.scanningKindIndex + 1
		nextNsIndex := 0
		
		return scanStepMsg{
			gvkIndex:        nextGvkIndex,
			namespaceIndex:  nextNsIndex,
			stepResources:   stepResources,
			stepFinalizers:  stepFinalizers,
		}
	} else {
		// Handle namespace-scoped resources
		if m.scanningNamespaceIndex >= len(m.namespaces) {
			// Move to next GVK
			m.scanningKindIndex++
			m.scanningNamespaceIndex = 0
			return m.startNextScanStep()
		}
		
		ns := m.namespaces[m.scanningNamespaceIndex]
		progressMessage = fmt.Sprintf("Scanning %s resources in namespace %s", gvr.Resource, ns)
		
		res := m.dyn.Resource(gvr).Namespace(ns)
		list, err := res.List(m.ctx, metav1.ListOptions{})
		if err == nil && list != nil {
			for _, item := range list.Items {
				finalizers := item.GetFinalizers()
				if len(finalizers) > 0 {
					stepResources = append(stepResources, ResourceWithFinalizers{
						GVR:        gvr,
						Namespace:  ns,
						Name:       item.GetName(),
						Object:     &item,
						Finalizers: finalizers,
					})
					stepFinalizers = append(stepFinalizers, finalizers...)
				}
			}
		}
		
		// Move to next namespace, or next GVK if this was the last namespace
		nextNsIndex := m.scanningNamespaceIndex + 1
		nextGvkIndex := m.scanningKindIndex
		if nextNsIndex >= len(m.namespaces) {
			nextGvkIndex++
			nextNsIndex = 0
		}
		
		// Update progress message in the model
		m.progressMessage = progressMessage
		
		return scanStepMsg{
			gvkIndex:        nextGvkIndex,
			namespaceIndex:  nextNsIndex,
			stepResources:   stepResources,
			stepFinalizers:  stepFinalizers,
		}
	}
}

func (m wizardModel) View() string {
	if m.child != nil {
		return m.child.View()
	}
	if m.err != nil {
		return lipgloss.NewStyle().Foreground(lipgloss.Color("9")).Render(m.err.Error())
	}
	if m.loadingFinalizers {
		titleStyle := lipgloss.NewStyle().
			Foreground(lipgloss.Color("205")).
			Background(lipgloss.Color("57")).
			Bold(true).
			Padding(0, 1)

		loadingStyle := lipgloss.NewStyle().
			Foreground(lipgloss.Color("11"))

		var progressSection string
		if m.progressTotal > 0 && m.progressCurrent > 0 {
			// Generate current progress message based on scanning state
			var currentMessage string
			if m.scanningKindIndex < len(m.kinds) {
				gvk := m.kinds[m.scanningKindIndex]
				gvr, _ := gvrFor(m.mapper, gvk)
				if isClusterScopedGVK(gvk) {
					currentMessage = fmt.Sprintf("Scanning cluster-scoped %s resources", gvr.Resource)
				} else if m.scanningNamespaceIndex < len(m.namespaces) {
					ns := m.namespaces[m.scanningNamespaceIndex]
					currentMessage = fmt.Sprintf("Scanning %s resources in namespace %s", gvr.Resource, ns)
				}
			}
			
			progressSection = fmt.Sprintf("\n%s\n\n%s (%d/%d)\n\n", 
				m.progress.View(), 
				currentMessage, 
				m.progressCurrent, 
				m.progressTotal)
		} else {
			progressSection = "\n" + loadingStyle.Render("🔄 Initializing scan...") + "\n\n"
		}

		return titleStyle.Render("Loading the finalizers") + "\n" +
			progressSection +
			lipgloss.NewStyle().Faint(true).Render("This may take a moment depending on the number of resources.")
	}
	return "loading…"
}
