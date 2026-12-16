# Déploiement et CI

Ce document décrit comment les serveurs MCP de go-mcp-platform et le service
d'approbation autonome sont empaquetés, configurés, déployés et validés.

## Vue d'ensemble

Trois images de conteneur sont produites à partir d'un seul module Go :

| Image | Point d'entrée | Rôle |
|---|---|---|
| `go-mcp-platform/mcp` | `cmd/mcp-server` | Un serveur MCP par famille d'outils (`kubernetes`, `argocd`, `prometheus`, `grafana`, `sparkhistory`, `developer`) |
| `go-mcp-platform/approval` | `cmd/approval-server` | Service d'approbation humaine hors bande avec l'UI Nuxt embarquée |
| `go-mcp-platform/developer` | `cmd/mcp-server` | Image de la famille developer ; ajoute le CLI Dagger épinglé requis par le chemin runner-host du SDK |

Les trois images sont basées sur `distroless/static-debian12:nonroot`,
s'exécutent avec l'UID 65532 et n'exposent aucun shell. Les sondes sont donc des
sondes HTTP `httpGet`. L'image developer embarque aussi un CLI Dagger lié
statiquement et un `XDG_CACHE_HOME` inscriptible (`/tmp/cache`).

## Topologie de déploiement

```mermaid
graph LR
  client[Client MCP] -->|HTTP streamable + jeton bearer| mcpK8s[MCP kubernetes]
  client --> mcpArgo[MCP argocd]
  client --> mcpProm[MCP prometheus]
  client --> mcpGraf[MCP grafana]
  client --> mcpSpark[MCP sparkhistory]
  client --> mcpDev[StatefulSet MCP developer]

  mcpK8s -->|approbation des écritures| approval[service d'approbation]
  mcpArgo -->|approbation des écritures| approval
  mcpGraf -->|approbation des écritures| approval
  mcpDev -->|approbation des écritures| approval

  approval -->|file / redis / postgresql / opensearch| store[(store d'approbation)]
  human[Navigateur humain] -->|OIDC + cookie| approval

  mcpK8s -->|in-cluster ou kubeconfig| k8s[(Clusters Kubernetes)]
  mcpArgo -->|HTTPS| argo[(ArgoCD)]
  mcpProm -->|HTTPS| prom[(Prometheus)]
  mcpGraf -->|HTTPS| graf[(Grafana)]
  mcpSpark -->|HTTPS, lecture seule| shs[(Spark History Server)]
  mcpDev -->|sidecar privilégié| engine[(Moteur Dagger)]
  mcpDev -->|HTTPS| gh[(GitHub)]
```

La famille `sparkhistory` n'a **aucune arête d'approbation** : chaque requête
vers le Spark History Server est un `GET` en lecture seule, elle est donc exclue
du graphe d'approbation et du fichier de credentials d'approbation.

Les Services MCP sont uniquement de type `ClusterIP`. Le port d'opérations
`9090` (`/healthz`, `/readyz`, `/metrics`), non authentifié, ne fait partie
d'aucun Service ni Ingress. Le service d'approbation est exposé via un Ingress
optionnel.

## Configuration et secrets

`cmd/mcp-server` charge un fichier YAML via `internal/serverconfig`. Le binaire
d'approbation charge son propre fichier YAML via `cmd/approval-server`. Les deux
rejettent les clés inconnues et valident les URL, les durées et les champs
obligatoires.

La priorité est **flags > environnement > fichier > valeurs par défaut**. Les
secrets ne sont que des références :

- `*File` lit un fichier, supprime les `\n`/`\r\n` finaux, rejette une valeur
  vide et rejette les fichiers de plus de 64 Kio.
- `*Env` lit une variable d'environnement et rejette une valeur absente ou vide.
- Si les deux sont définis, `*File` gagne.
- Les secrets sont résolus **après** le démarshalling viper : ils n'entrent
  jamais dans l'espace de clés de viper ni dans `AllSettings()`.

Le chart Helm monte chaque secret en fichier en lecture seule. Aucun secret
n'est passé en argument ni en variable d'environnement dans le chemin
Kubernetes.

La famille `sparkhistory` ajoute quatre catégories de secrets optionnelles par
instance : nom d'utilisateur Basic, mot de passe Basic, jeton bearer et valeurs
d'en-têtes fixes de reverse proxy. Toutes sont des références de fichiers dans le
ConfigMap rendu, et le Secret de la famille ne contient que les valeurs
configurées. Le chart rejette un en-tête `Authorization` fixe, un couple Basic
incomplet, des valeurs inline combinées à `existingSecret`, et des clés de
Secret invalides ou dupliquées. Les limites de nombre et de taille des en-têtes
(au plus 32 en-têtes, 4096 octets par valeur, 16384 octets cumulés) sont
appliquées au chargement de la configuration par le processus, pas au rendu.

## Chart Helm

`helm/go-mcp-platform` déploie le service d'approbation et, pour chaque famille MCP
activée, un Deployment, un Service, une ConfigMap, un Secret et un
ServiceAccount. La famille developer est un **StatefulSet** et non un
Deployment : le workspace et le cache du moteur ont besoin de PVC stables par
réplique via `volumeClaimTemplates`. En mode `sidecar`, elle exécute un
conteneur `dagger-engine` privilégié dans le même pod.

Valeurs par défaut de sécurité :

- Le RBAC Kubernetes est en lecture seule (`get`, `list`, `watch`).
  `allowWrite` et `allowExec` sont des opt-ins explicites et dangereux.
- L'authentification MCP est activée. Un jeton admin aléatoire est généré quand
  aucun jeton n'est configuré.
- L'approbation est activée pour les familles capables d'écriture.
- Les pods s'exécutent en non-root, avec un système de fichiers racine en
  lecture seule, les capabilities supprimées et
  `seccompProfile: RuntimeDefault`. Un `emptyDir` est monté sur `/tmp`.
- Le store `file` utilise un PVC avec `fsGroup: 65532` et
  `strategy: Recreate`.

Le chart échoue au rendu lorsque :

- `approval.replicaCount > 1` ou l'HPA est activé avec un store
  `memory`/`file`.
- Une famille est activée sans cluster/instance.
- `mcp.auth.enabled` est faux alors que `allowWrite` ou `allowExec` est vrai.
- OIDC est activé sans issuer ni client ID.
- OIDC est activé sans client secret (un secret généré ne peut pas
  s'authentifier auprès de l'IdP).
- Le store `file` est sélectionné avec `persistence.enabled: false` (le
  filesystem racine est en lecture seule et aucun volume n'est monté sur le
  chemin du store).
- Une clé obligatoire manque dans un `existingSecret` (vérifié via `lookup`
  quand un cluster est disponible).
- `developer.engine.mode=cloud` ou `dagger-kubernetes` n'a pas de token Dagger
  Cloud.
- `developer.engine.mode=dagger-kubernetes` n'a pas de `cloudURL`.
- `developer.engine.mode=sidecar` désactive la persistance du moteur sans
  acquittement explicite du cache froid.
- `developer.egress.allowLocalNetwork=true` sans
  `egress.acknowledgeLocalNetworkRisk=true`.
- `developer.replicaCount > 1` ou l'HPA est activé avec un PVC workspace
  `ReadWriteOnce`.
- L'approbation developer est activée sans `github.existingSecret` (qui doit
  contenir une clé `approval-token`) et `github.approvalTokenHash`.
- `sparkhistory` n'a aucune instance, une instance sans `url`, un couple Basic
  incomplet, une valeur inline alors que `existingSecret` est défini, un en-tête
  `Authorization` fixe, ou une entrée d'en-tête sans `value`/`valueKey`.

## Pipeline CI

`.github/workflows/ci.yml` appelle un module Dagger (`.dagger/`) épinglé à
Dagger `v0.21.10`. Le module n'appelle jamais `Golang.Ci` en amont, car il
exécute `gofumpt -w` sur tout le dépôt.

```mermaid
graph TD
  lint[Lint : golangci-lint v2.14] --> vet[Vet]
  vet --> build[Build]
  build --> test[Test]
  test --> codecov[Codecov si jeton présent]
  codecov --> vuln[Vulncheck]
  vuln --> components[check_components.sh]
  components --> ui[Build UI + fraîcheur de dist]
  ui --> lintImages[hadolint des deux Dockerfiles]
  lintImages --> images[Build des trois images]
  images --> helmLint[helm lint]
  helmLint --> helmDrift[Dérive schéma/README]
  helmDrift --> helmTemplate[helm template + kubeconform + garde-fous]
  helmTemplate --> publish[Publication images + chart hors dry-run]
```

`Test` exécute `go test` sur le module et écrit `coverage.out` ; aucun binaire
de test externe n'est nécessaire. `helm template` rend les valeurs par défaut et
chaque fixture, fait échouer les garde-fous attendus, puis exécute
`scripts/check_helm_sparkhistory.sh`, qui vérifie le câblage Spark History
Server (références et plafonds du ConfigMap, Secret généré ou existant, aucune
fuite de valeur inline, ressources communes, aucune configuration, volume,
credential ni egress d'approbation). `make helm-template` local exécute le même
script. `Lint` installe
`golangci-lint@v2.14.0` dans `/usr/local/bin`, hors du `$GOPATH/bin` monté en
cache.

## Séquence d'approbation entre pods

```mermaid
sequenceDiagram
  participant LLM as Client MCP / LLM
  participant MCP as Pod serveur MCP
  participant AP as Pod service d'approbation
  participant H as Navigateur humain
  participant S as Store d'approbation

  LLM->>MCP: appel d'outil d'écriture (dryRun=true)
  MCP-->>LLM: aperçu + argsHash
  LLM->>MCP: appel d'outil d'écriture (confirmed=true)
  MCP->>AP: POST /api/v1/approvals (jeton serveur)
  AP->>S: Création d'un enregistrement en attente
  AP-->>MCP: approvalId + URL
  MCP-->>LLM: URL d'approbation / elicitation
  H->>AP: Connexion OIDC + approbation
  AP->>S: Decide(approve)
  MCP->>AP: GET /decision?wait=30s
  AP-->>MCP: approuvé + reçu signé
  MCP->>MCP: vérification du reçu + argsHash
  MCP-->>LLM: exécution de l'écriture
```

Le serveur MCP échoue fermé : un service d'approbation injoignable, un mauvais
reçu, un hash différent, un refus ou une expiration empêchent l'exécution.

## Plongées dans l'implémentation

### `internal/serverconfig`

`Load` construit une instance viper avec le support d'environnement
`MCP_PLATFORM_*`, applique les valeurs par défaut, lit le fichier YAML, applique les
surcharges CLI, démarshalle avec `ErrorUnused: true`, résout les références de
secrets, valide la famille sélectionnée puis appelle `validate.Struct`. `Build`
traduit les entrées de famille en configurations `components/tool/*` existantes
et appelle le `pkg/servers/*.NewServer` correspondant. La construction des
clients reste paresseuse.

### Port d'opérations

`cmd/mcp-server` possède les deux serveurs HTTP. L'écouteur MCP utilise
`srv.HTTPHandler()` ; l'écouteur d'opérations utilise
`serverconfig.OpsHandler`. Sur `SIGINT`/`SIGTERM`, l'écouteur MCP draine en
premier, puis l'écouteur d'opérations, avec un budget de 10 s. Avec
`--transport stdio`, aucun écouteur n'est démarré.

### Module Dagger

`.dagger/` est un module Go imbriqué, invisible pour `go build`, `go vet` et
`golangci-lint` du dépôt. Il dépend de
`disaster37/dagger-library-go@2.0.20` épinglé au commit
`e205189be6eba617e7bcc870db2e73a04171f38e`. Le module expose des fonctions
granulaires (`lint`, `vet`, `build`, `test`, `vulncheck`, `check-components`,
`ui`, `lint-images`, `image-mcp`, `image-approval`, `image-developer`, `helm-lint`,
`helm-template`, `helm-schema`, `helm-docs`, `helm-publish`, `ci`).

### Build des images

`Dockerfile.mcp` et `Dockerfile.approval` épinglent chaque image de base par tag
et digest. L'image d'approbation construit l'UI Nuxt dans une étape Node et
copie le résultat par-dessus le `ui/dist` versionné avant `go build`, afin que
l'UI embarquée soit toujours construite depuis les sources. La fonction Dagger
`ui` vérifie séparément que le `dist` versionné n'est pas obsolète.

### Câblage des secrets du chart

Le chart génère un secret de reçu partagé et un jeton d'approbation par famille
capable d'écriture. Le jeton en clair est écrit dans le Secret de la famille ;
son hash SHA-256 est écrit dans le fichier de credentials d'approbation sous la
forme `<famille>=sha256:<hash>@<instances>`. `lookup` préserve les valeurs
générées lors des upgrades. `existingSecret` est pris en charge pour chaque
composant porteur de secret et constitue le chemin de production recommandé
(ExternalSecrets/SealedSecrets).
