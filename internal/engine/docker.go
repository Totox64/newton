package engine

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"newton/internal/dockerproxy"
)

// dockerFor démarre le proxy Docker d'une exécution : l'agent ne voit que lui (DOCKER_HOST), jamais le Docker
// de l'utilisateur, et ses identifiants Docker lui sont cachés (DOCKER_CONFIG vide). stop supprime ensuite
// les conteneurs et les réseaux que l'exécution a créés.
func (e *Engine) dockerFor(runID int64) (env []string, stop func(), err error) {
	if err := os.MkdirAll(e.d.RunDir, 0o700); err != nil {
		return nil, nil, err
	}
	config := filepath.Join(e.d.DataDir, "docker-config")
	if err := os.MkdirAll(config, 0o700); err != nil {
		return nil, nil, err
	}
	if err := os.Chmod(config, 0o700); err != nil {
		return nil, nil, err
	}
	sock := filepath.Join(e.d.RunDir, "docker-"+strconv.FormatInt(runID, 10)+".sock")
	px, err := dockerproxy.Start(sock, e.d.DockerSock)
	if err != nil {
		return nil, nil, err
	}
	stop = func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		e.logErr("suppression des conteneurs de l'exécution", px.Close(ctx))
	}
	return []string{"DOCKER_HOST=unix://" + sock, "DOCKER_CONFIG=" + config}, stop, nil
}
