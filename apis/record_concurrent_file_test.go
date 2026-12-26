package apis_test

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

// ruxbase: an update never writes a file field that it didn't change

func TestRecordUpdateKeepsConcurrentFileReplacement(t *testing.T) {
	updates := map[string]func(env *concEnv, r string) (values, files map[string]string){
		"number modifier": func(*concEnv, string) (map[string]string, map[string]string) {
			return map[string]string{"n+": "1"}, nil
		},
		"relation": func(env *concEnv, _ string) (map[string]string, map[string]string) {
			return map[string]string{"rel": env.targets[1]}, nil
		},
		"relation modifier": func(env *concEnv, _ string) (map[string]string, map[string]string) {
			return map[string]string{"rel+": env.targets[1]}, nil
		},
		"another file": func(*concEnv, string) (map[string]string, map[string]string) {
			return nil, map[string]string{"doc": "doc.txt"}
		},
	}

	for _, variant := range concVariants {
		for name, update := range updates {
			if variant.batch && name == "another file" {
				continue // the batch helper sends JSON only
			}
			t.Run(variant.name+"/"+name, func(t *testing.T) {
				env := newConcEnv(t, variant)
				r := env.seed(map[string]any{"files": []any{newTestFile(t, "a.txt"), newTestFile(t, "b.txt")}})
				names := env.find(r).GetStringSlice("files")
				values, files := update(env, r.Id)

				var during []string
				res := env.interleave(func() *httptest.ResponseRecorder {
					if files != nil {
						return env.upload(r, values, files, true)
					}
					body := `{`
					for k, v := range values {
						if k == "n+" {
							body += `"n+":` + v
						} else {
							body += `"` + k + `":["` + v + `"]`
						}
					}
					return env.patch(r, body+`}`, true)
				}, func() {
					env.expectStatus(env.upload(r, map[string]string{"files-": names[0]}, map[string]string{"files+": "c.txt"}, false), http.StatusOK)
					during = env.find(r).GetStringSlice("files")
				})
				env.expectStatus(res, http.StatusOK)

				if now := env.find(r).GetStringSlice("files"); !slices.Equal(now, during) {
					t.Fatalf("expected files %v, got %v", during, now)
				}
				for _, file := range during {
					if !env.fileExists(r, file) {
						t.Fatalf("missing file %q", file)
					}
				}
			})
		}
	}
}

func TestRecordPrependToSingleFileLeavesNoOrphan(t *testing.T) {
	env := newConcEnv(t, concVariant{name: "rest"})
	r := env.seed(nil)

	res := env.interleave(
		func() *httptest.ResponseRecorder {
			return env.upload(r, nil, map[string]string{"+doc": "first.txt"}, true)
		},
		func() {
			env.expectStatus(env.upload(r, nil, map[string]string{"doc": "second.txt"}, false), http.StatusOK)
		},
	)
	env.expectStatus(res, http.StatusOK)

	fsys, err := env.app.NewFilesystem()
	if err != nil {
		t.Fatal(err)
	}
	defer fsys.Close()
	objects, err := fsys.List(r.BaseFilesPath())
	if err != nil {
		t.Fatal(err)
	}
	stored := env.find(r).GetString("doc")
	for _, object := range objects {
		if object.Key != r.BaseFilesPath()+"/"+stored {
			t.Fatalf("unreferenced file %q", object.Key)
		}
	}
	if !env.fileExists(r, stored) {
		t.Fatalf("missing file %q", stored)
	}
}
