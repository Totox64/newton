package engine

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"newton/internal/dockerproxy"
)

// dataLabel est la valeur de l'étiquette newton.data : le dossier de données, absolu. Il est verrouillé par
// une seule instance, donc tout ce qui porte cette étiquette est à l'instance en cours ou à une précédente.
func (e *Engine) dataLabel() string {
	if abs, err := filepath.Abs(e.d.DataDir); err == nil {
		return abs
	}
	return e.d.DataDir
}

// dockerFor démarre le proxy Docker d'une exécution : l'agent ne voit que lui (DOCKER_HOST), jamais le Docker
// de l'utilisateur, et ses identifiants Docker lui sont cachés (DOCKER_CONFIG vide). Tout ce que l'exécution
// crée porte les étiquettes newton.data et newton.run ; stop supprime ensuite les conteneurs, les réseaux
// et les volumes de l'exécution, sans limite de durée globale (chaque suppression a la sienne).
//
// slice est la slice de l'exécution (vide sans plafond) : si le démon réservé peut y ranger ses conteneurs,
// le proxy l'impose à chaque création, de sorte que leur mémoire et leur CPU comptent dans la part de machine.
//
// tmpDir is the agent's private /tmp (empty without one), where the proxy moves the mounts from /tmp.
func (e *Engine) dockerFor(runID int64, slice, tmpDir string) (env []string, stop func(), err error) {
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
	labels := map[string]string{dockerproxy.LabelData: e.dataLabel(), dockerproxy.LabelRun: e.mark(runID)}
	opts := dockerproxy.Options{Labels: labels, TmpDir: tmpDir}
	if slice != "" && e.d.DockerSock != "" {
		if why := e.dockerCapProblem(); why == "" {
			opts.CgroupParent = slice
		} else if dockerproxy.Available(e.d.DockerSock) {
			e.d.Log.Warn("conteneurs de l'exécution non plafonnés", "exécution", runID, "raison", why)
		}
	}
	px, err := dockerproxy.StartWith(sock, e.d.DockerSock, opts)
	if err != nil {
		// Un autre Newton a pu supprimer le dossier vide entre-temps : on le refait et on réessaie une fois.
		if mkErr := os.MkdirAll(e.d.RunDir, 0o700); mkErr != nil {
			return nil, nil, err
		}
		if px, err = dockerproxy.StartWith(sock, e.d.DockerSock, opts); err != nil {
			return nil, nil, err
		}
	}
	stop = func() {
		// Close always runs, to shut the proxy down. Without a configured Docker nothing could be created, so
		// the failure to list resources is not an error.
		if err := px.Close(context.Background()); e.d.DockerSock != "" {
			e.logErr("suppression des conteneurs de l'exécution", err)
		}
	}
	return []string{"DOCKER_HOST=unix://" + sock, "DOCKER_CONFIG=" + config}, stop, nil
}

// sweepDocker supprime ce qu'une instance précédente de ce dossier de données a laissé dans le Docker réservé
// (arrêt brutal). Sans Docker réservé, ne fait rien et ne bloque pas.
func (e *Engine) sweepDocker() {
	if e.d.DockerSock == "" || !dockerproxy.Available(e.d.DockerSock) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	e.logErr("nettoyage du Docker réservé au démarrage", dockerproxy.Sweep(ctx, e.d.DockerSock, e.dataLabel(), e.instance+"-"))
}
