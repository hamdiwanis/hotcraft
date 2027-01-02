package main

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// recipes are the files of the project that say how to build.
type recipes struct {
	files []string
	built map[string]string // their stamps at the last build
	told  map[string]string // and when hcc last spoke of them
}

var recipeNames = []string{"CMakeLists.txt", "Makefile", "makefile", "GNUmakefile", "meson.build", "meson_options.txt", "SConstruct", "SConscript", "xmake.lua", "premake5.lua"}

// findRecipes looks in the folders of the sources, and in those above them up to
// one that the build's folder is in too.
func (r *runner) findRecipes() {
	base, err := filepath.Abs(r.base)
	if r.command == "" || err != nil {
		return
	}
	folders := map[string]bool{"/": true}
	for _, f := range r.s.Files() {
		for dir := filepath.Dir(f); !folders[dir]; dir = filepath.Dir(dir) {
			if folders[dir] = true; inside(base, dir) {
				break
			}
		}
	}
	r.recipes.files = nil
	delete(folders, "/")
	for dir := range folders {
		if _, err := os.Stat(filepath.Join(dir, "CMakeCache.txt")); err == nil {
			continue // cmake writes what is there
		}
		list, _ := os.ReadDir(dir)
		for _, d := range list {
			if n := d.Name(); slices.Contains(recipeNames, n) || slices.Contains([]string{".cmake", ".mk", ".pro"}, filepath.Ext(n)) {
				r.recipes.files = append(r.recipes.files, filepath.Join(dir, n))
			}
		}
	}
	slices.Sort(r.recipes.files)
}

func inside(path, dir string) bool {
	return path == dir || strings.HasPrefix(path, strings.TrimSuffix(dir, "/")+"/")
}

// recipesBuilt takes note of a build.
func (r *runner) recipesBuilt() {
	r.findRecipes()
	r.recipes.built = stamps(r.recipes.files)
	r.recipes.told = maps.Clone(r.recipes.built)
}

// unbuiltRecipes returns those that were saved since the last build.
func (r *runner) unbuiltRecipes() []string {
	return slices.Sorted(maps.Keys(diff(r.recipes.built, stamps(slices.Collect(maps.Keys(r.recipes.built))))))
}

// recipesSaved says so if that happened: nothing else does before the next build.
func (r *runner) recipesSaved() {
	if r.first != nil {
		return
	} else if r.recipes.built == nil {
		r.recipesBuilt()
	}
	now := stamps(slices.Collect(maps.Keys(r.recipes.told)))
	changed := slices.Sorted(maps.Keys(diff(r.recipes.told, now)))
	r.recipes.told = now
	if len(changed) > 0 && (r.team == nil || r.team.leads(r)) {
		r.say("·", "%s saved. That counts from the next build on: %s", files(changed, 0, false), r.howToRestart())
	}
}
