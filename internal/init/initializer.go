package init

import (
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"carya/internal/config"
	"carya/internal/features/engine"
	"carya/internal/features/watcher"
	"carya/internal/git"
	"carya/internal/identity"
	"carya/internal/repository"
)

// Initializer manages the initialization process for a new Carya repository
type Initializer struct {
	repo            *repository.Repository
	enabledFeatures []string
	engineFeature   *engine.EngineFeature
	watcherFeature  *watcher.WatcherFeature
	featureErrors   map[string]error
}

// NewInitializer creates a new initializer with specified features
// enabledFeatures should contain feature keys like "featcom", "housekeep"
func NewInitializer(enabledFeatures []string) (*Initializer, error) {
	repo, err := repository.New()
	if err != nil {
		log.Printf("Failed to create repository: %v", err)
		return nil, fmt.Errorf("failed to create repository: %w", err)
	}

	return &Initializer{
		repo:            repo,
		enabledFeatures: enabledFeatures,
	}, nil
}

// isFeatureEnabled checks if a feature key is in the enabled features list
func (i *Initializer) isFeatureEnabled(featureKey string) bool {
	for _, key := range i.enabledFeatures {
		if key == featureKey {
			return true
		}
	}
	return false
}

// Initialize sets up the repository and all features.
// Base setup failures (repo, shadow) return a hard error.
// Individual feature failures are collected in featureErrors so
// other features can still proceed.
func (i *Initializer) Initialize() error {
	i.featureErrors = make(map[string]error)

	// Create .carya directory
	if err := i.repo.EnsureExists(); err != nil {
		log.Printf("Failed to create repository: %v", err)
		return fmt.Errorf("failed to create repository: %w", err)
	}

	// Keep .carya/ out of git through info/exclude, never by editing the
	// tracked .gitignore (non-fatal).
	_ = i.repo.EnsureLocallyIgnored()

	shadow := git.NewShadowRepo(i.repo.CaryaPath(), i.repo.RootPath())
	if err := shadow.Initialize(); err != nil {
		log.Printf("Failed to initialize shadow repository: %v", err)
		return fmt.Errorf("failed to initialize shadow repository: %w", err)
	}

	_ = shadow.SeedIndexFromMainHEAD()

	userIdentity := identity.NewUserIdentity(i.repo.CaryaPath())
	_, _ = userIdentity.GetOrCreate()

	if i.isFeatureEnabled("featcom") {
		i.engineFeature = engine.NewEngineFeature()
		if err := i.engineFeature.Initialize(i.repo); err != nil {
			log.Printf("Failed to initialize engine: %v", err)
			i.featureErrors["featcom"] = fmt.Errorf("engine: %w", err)
		} else {
			i.watcherFeature = watcher.NewWatcherFeature()
			if err := i.watcherFeature.InitializeWithEngine(i.repo, i.engineFeature.Engine()); err != nil {
				log.Printf("Failed to initialize watcher: %v", err)
				i.featureErrors["featcom"] = fmt.Errorf("watcher: %w", err)
			}
		}
	}

	if i.isFeatureEnabled("teamsync") {
		teamCfg := config.TeamConfig{AutoPublish: true, AutoFetch: true, AutoPush: true}
		if err := config.SaveTeamConfig(i.repo.CaryaPath(), teamCfg); err != nil {
			i.featureErrors["teamsync"] = err
		}
	}

	return nil
}

// FeatureErrors returns per-feature initialization errors.
// Features not in the map initialized successfully.
func (i *Initializer) FeatureErrors() map[string]error {
	return i.featureErrors
}

// Run starts the initialized system (only if features are enabled)
func (i *Initializer) Run() error {
	// Only run if we have features to run
	if !i.isFeatureEnabled("featcom") {
		fmt.Println("No background features to run. Repository is ready!")
		return nil
	}

	// Start engine
	if i.engineFeature != nil {
		if err := i.engineFeature.Start(); err != nil {
			log.Printf("Failed to start engine: %v", err)
			return fmt.Errorf("failed to start engine: %w", err)
		}
		defer i.engineFeature.Stop()
	}

	// Start watcher
	if i.watcherFeature != nil {
		if err := i.watcherFeature.Start(); err != nil {
			log.Printf("Failed to start watcher: %v", err)
			return fmt.Errorf("failed to start watcher: %w", err)
		}
		defer i.watcherFeature.Stop()
	}

	fmt.Println("Carya is now watching for file changes...")
	fmt.Println("Press Ctrl+C to stop")

	// Wait for interrupt signal
	c := make(chan os.Signal, 1)
	signal.Notify(c, os.Interrupt, syscall.SIGTERM)
	<-c

	fmt.Println("\nShutting down Carya...")
	return nil
}
