# Caméras (`ion-camera`)

Chaque caméra IP (RTSP, ONVIF) devient un objet Ion. Son image s'affiche dans l'interface :
instantané rafraîchi sur la tuile du tableau de bord et des pièces, flux en direct sur la tuile
(bouton ▶) et sur la page de l'objet. La détection (mouvement, personnes) n'est pas faite.

## Choix technique : relayer sans transcoder

Ion doit tenir sur une box MXQ Pro ou un vieux Raspberry Pi. Décoder puis réencoder de la vidéo
y est hors de portée (un flux 1080p occupe un cœur entier, et ces machines n'ont pas d'encodeur
matériel utilisable). Le connecteur ne touche donc **jamais aux images** :

```
caméra ──RTSP (H.264/H.265, TCP)──▶ ion-camera ──HTTP, MP4 fragmenté──▶ core ──API──▶ navigateur (MSE)
```

1. `ion-camera` lit la caméra en RTSP (bibliothèque Go `gortsplib`, sur TCP : pas de port UDP à
   ouvrir, pas de paquets perdus en Wi-Fi).
2. Il **réemballe** chaque image H.264 ou H.265 telle quelle dans du MP4 fragmenté (un fragment par
   image, `mediacommon`), sans la décoder. Coût : quelques copies de mémoire.
3. Le core relaie ces octets à l'interface (`GET /api/devices/{id}/camera/live.mp4`) : l'interface
   ne parle toujours qu'au core, et le connecteur peut tourner sur une autre machine que le core,
   près des caméras.
4. Le navigateur lit le flux avec Media Source Extensions (`ManagedMediaSource` sur iPhone et iPad),
   le décodage se fait sur le poste qui regarde, avec son accélération matérielle.

La caméra n'est lue **que pendant qu'on la regarde**, et une seule fois quel que soit le nombre
d'écrans ouverts. La lecture s'arrête 10 s après le départ du dernier spectateur. Le reste du temps,
le connecteur se contente d'un `DESCRIBE` RTSP toutes les 5 minutes pour savoir si la caméra répond.
Les images depuis la dernière image clé sont gardées en mémoire pendant la lecture (3 Mo au plus par
caméra) pour qu'un nouvel écran démarre tout de suite au lieu d'attendre la prochaine image clé.

Retard affiché : de l'ordre d'une demi-seconde à une seconde (le lecteur saute en avant s'il prend
plus de 1,5 s de retard).

Pourquoi pas les autres pistes :

| Piste | Écartée parce que |
| --- | --- |
| **go2rtc** (WebRTC, MSE) | très bon outil et latence plus faible en WebRTC, mais c'est un second serveur de 15 Mo avec sa propre configuration, son interface et sa pile WebRTC (STUN, ports UDP) ; il ne connaît pas le protocole Ion. Le mode MSE de go2rtc est celui retenu ici. Il reste possible de pointer une caméra Ion sur un flux RTSP re-servi par go2rtc ou MediaMTX. |
| **MJPEG** | les caméras n'envoient presque toutes que du H.264/H.265 : il faudrait décoder et réencoder en JPEG, 25 fois par seconde. |
| **HLS** | 3 à 10 s de retard, et des segments à écrire et servir. |
| **ffmpeg en permanence** | un processus de 30 à 60 Mo par caméra, même pour un simple remuxage. |

Limites qui en découlent :

- **Codecs** : H.264 et H.265 seulement (le MJPEG et le MPEG-4 de très vieilles caméras ne passent
  pas). Le **H.265** ne se lit que dans les navigateurs qui le décodent (Safari ; Chrome et Edge
  selon la machine) ; sinon, choisir le flux secondaire de la caméra, presque toujours en H.264.
- **Son** : pas transmis pour l'instant (vidéo seule).
- Pas d'enregistrement.

## Instantanés

La tuile affiche une image fixe, rafraîchie toutes les 15 s tant que la page est visible. Elle vient,
dans cet ordre :

1. de l'**URL d'instantané de la caméra** (fournie par ONVIF, `GetSnapshotUri`) : un simple JPEG,
   rien à calculer ;
2. sinon de **ffmpeg**, s'il est installé : il décode une image du flux (quelques centaines de ms de
   calcul sur une petite carte, seulement quand une image est demandée) ;
3. sinon, pas d'instantané : la tuile propose le direct.

Une image est réutilisée pendant 5 s (`-snapshot-cache`), si bien que plusieurs écrans ouverts ne font
pas travailler la caméra davantage.

## Lancer

```sh
make build
./bin/ion-camera -find                                    # caméras ONVIF du réseau
./bin/ion-camera -probe 192.168.1.40 -user admin -pass …  # vérifie une caméra ONVIF (flux, instantané, codec)
./bin/ion-camera -probe 'rtsp://admin:…@192.168.1.40:554/stream1'
./bin/ion-camera                                          # puis ajout des caméras depuis l'interface
```

Avec `./dev.sh`, il est lancé par défaut (`CAMERA=off` dans `dev.env` pour s'en passer). Sur Mac,
`brew install ffmpeg` donne les instantanés des caméras qui n'ont pas d'URL d'image.

| Option | Défaut | Rôle |
| --- | --- | --- |
| `-broker` | `tcp://127.0.0.1:1883` (`$ION_BROKER`) | broker MQTT du core |
| `-node` | `camera` | identifiant du nœud |
| `-password` | `$ION_PASSWORD` | mot de passe du nœud si le core a un fichier `-auth` |
| `-cameras` | `$CAMERAS` | caméras fixes, `Nom=rtsp://user:pass@hôte/chemin` séparées par `;` |
| `-store` | `camera-store.json` (`$CAMERA_STORE`) | caméras ajoutées depuis Ion (avec leurs mots de passe, fichier en 0600) |
| `-http` | `:8091` (`$CAMERA_HTTP`) | serveur vidéo que lit le core |
| `-public-url` | adresse vers le broker | URL de ce serveur vue du core (`$CAMERA_PUBLIC_URL`), à donner si la détection se trompe (Docker, plusieurs interfaces) |
| `-token` | aléatoire | clé exigée par le serveur vidéo (`$CAMERA_TOKEN`) |
| `-discover` | `true` | cherche les caméras ONVIF du réseau (WS-Discovery, toutes les 10 min) |
| `-ffmpeg` | `auto` (`$CAMERA_FFMPEG`) | ffmpeg pour les instantanés : chemin, `auto` (dans le PATH) ou `off` |
| `-snapshot-cache` | `5s` | durée de réutilisation d'un instantané |
| `-check` | `5m` | intervalle de vérification des caméras au repos (DESCRIBE RTSP, sans vidéo) |
| `-grace` | `10s` | la caméra reste lue ce temps après le départ du dernier spectateur |
| `-find`, `-probe` | | outils de diagnostic (voir plus haut) |

## Ajouter une caméra

**Depuis l'interface** : page *Connecteurs*, carte *camera*. Les caméras ONVIF trouvées sur le réseau
sont listées : un clic reprend leur adresse. Donner un nom, l'adresse, l'utilisateur et le mot de
passe de la caméra, puis *Ajouter la caméra*.

- **Adresse ONVIF** (`192.168.1.40`, `192.168.1.40:8000`, ou l'URL du service) : le connecteur
  demande à la caméra son flux principal, son URL d'instantané, sa marque, son modèle et son adresse
  MAC (qui permet de la fusionner avec sa vue Bbox ou Deco). ONVIF doit souvent être activé dans
  l'application de la caméra, parfois avec un compte à part.
- **URL RTSP** (`rtsp://192.168.1.40:554/…`) : pour une caméra sans ONVIF. L'utilisateur et le mot de
  passe peuvent être dans l'URL ou dans les champs. Quelques chemins courants : Reolink
  `/h264Preview_01_main` (ou `_sub`), Hikvision `/Streaming/Channels/101` (`102` pour le secondaire),
  Dahua `/cam/realmonitor?channel=1&subtype=0`, TP-Link Tapo `/stream1` (`stream2`).

Les caméras ajoutées sont gardées dans `camera-store.json`. Supprimer l'objet dans Ion oublie la
caméra. Celles de `-cameras` ne s'enlèvent pas depuis Ion.

**Depuis une automatisation ou l'API** : commandes de l'objet `camera.cameras` :

```sh
curl -X POST localhost:8080/api/devices/camera.cameras/actions \
  -d '{"cmd":"x-camera.cameras.add","args":{"name":"Portail","url":"192.168.1.40","user":"admin","password":"…"}}'
```

`x-camera.cameras.remove` (`name`) retire une caméra, `x-camera.cameras.discover` relance la recherche ONVIF.

Pour un petit écran ou une connexion lente, préférer le **flux secondaire** (plus petit) : le
connecteur prend le premier profil ONVIF, qui est en général le principal ; donner alors l'URL RTSP
du secondaire.

## Objets

**`camera.<nom>`**, capacité `camera` du catalogue :

| Attribut | Rôle |
| --- | --- |
| `camera.online` | la caméra a répondu à la dernière vérification |
| `camera.streaming` | quelqu'un regarde : le connecteur lit la caméra |
| `camera.viewers` | nombre d'écrans qui regardent |
| `camera.codec` | codec au format MSE, par ex. `avc1.640028` (H.264) ou `hvc1.1.6.L120.90` (H.265) |
| `camera.width`, `camera.height` | taille de l'image |
| `camera.snapshot` | un instantané peut être servi |
| `camera.endpoint` | adresse du serveur vidéo du connecteur, pour le core seulement (masquée dans l'interface) |

`camera.online` peut servir dans une automatisation (alerte si une caméra ne répond plus).

**`camera.cameras`** : liste des caméras (`x-camera.cameras.count`, `.list`), caméras ONVIF trouvées
et pas encore ajoutées (`.found`), commandes `add`, `remove`, `discover`.

## API du core

| Requête | Réponse |
| --- | --- |
| `GET /api/devices/{id}/camera/live.mp4` | flux MP4 fragmenté sans fin ; l'en-tête `X-Codec` donne le codec à passer à `MediaSource.isTypeSupported` |
| `GET /api/devices/{id}/camera/snapshot.jpg` | image JPEG |

Le jeton de l'API peut aussi passer en `?access_token=` (une balise `<img>` ne sait pas envoyer
d'en-tête). Le core ne fait que copier les octets du serveur vidéo du connecteur, à l'adresse
`camera.endpoint` de l'objet ; ce serveur exige la clé `k` de cette adresse.

Sécurité : les mots de passe des caméras restent dans le connecteur (`camera-store.json`, jamais dans
MQTT ni dans l'API). Le core relaie vers l'adresse qu'un connecteur annonce : avec un fichier `-auth`,
seuls les nœuds connus peuvent en annoncer une.

## Essayé

Testé dans le conteneur de développement avec une fausse caméra RTSP (serveur `gortsplib` diffusant
un fichier H.264) : lecture directe et via le core, partage d'une même session RTSP entre deux
spectateurs, arrêt de la lecture après le dernier, paramètres SPS/PPS dans le SDP ou seulement dans le
flux, instantané par ffmpeg et par URL HTTP (authentification basique et digest), réponses ONVIF
simulées. Lecture vérifiée dans Chrome (page de l'objet et tuile du tableau de bord). **Pas encore
essayé avec une vraie caméra**, ni la découverte ONVIF sur un vrai réseau, ni Safari/iPhone.
