# Connecteur Fire TV (`ion-firetv`)

Pilote les Amazon Fire TV (Stick, Stick 4K, Cube) du réseau local par ADB, le protocole de
débogage d'Android (port 5555), sans compte Amazon ni cloud. Un seul processus gère toutes les
clés ; il peut tourner sur la même machine que le core. Client ADB écrit en Go, aucun outil
Android à installer. Environ 10 Mo de RAM.

## Préparer chaque Fire TV (une fois)

1. **Activer les options pour développeurs** : Paramètres > Ma Fire TV > À propos, puis cliquer
   7 fois sur le nom de l'appareil (sur les anciens modèles le menu « Options pour les
   développeurs » est déjà là).
2. **Activer le débogage ADB** : Paramètres > Ma Fire TV > Options pour les développeurs >
   Débogage ADB : activé.
3. **Noter l'adresse IP** : Paramètres > Ma Fire TV > À propos > Réseau, et la réserver dans la
   box (bail DHCP fixe) pour qu'elle ne change pas.
4. **Accepter la clé** : au premier lancement du connecteur, la TV affiche « Autoriser le
   débogage USB ? ». Cocher « Toujours autoriser depuis cet ordinateur » puis OK. Le connecteur
   attend 60 s (`-auth-wait`) ; sans réponse il réessaie une minute plus tard, et l'appareil
   affiche `x-firetv.adb.status = unauthorized`.

La clé ADB est créée au premier lancement dans `~/.config/ion-firetv/adbkey`
(`~/Library/Application Support/ion-firetv` sur macOS, ou `-data`). Gardez ce fichier : en
le perdant il faut réaccepter la clé sur chaque TV. Une clé `~/.android/adbkey` existante peut
être copiée à sa place.

## Lancer

```sh
make build
./bin/ion-firetv -broker tcp://192.168.1.10:1883 -hosts 192.168.1.40,192.168.1.41
```

En développement, `./dev.sh` l'ouvre dans son propre terminal dès que `FIRETV_HOSTS` est
renseigné dans `dev.env` (`ION_FIRETV_ARGS=-debug` pour plus de détails). `./dev.sh firetv` le
lance seul.

| Option | Défaut | Rôle |
| --- | --- | --- |
| `-broker` | `tcp://127.0.0.1:1883` (`$ION_BROKER`) | broker MQTT du core |
| `-node` | `firetv` | identifiant du nœud |
| `-password` | `$ION_PASSWORD` | mot de passe du nœud si le core a un fichier `-auth` |
| `-hosts` | `$FIRETV_HOSTS` | adresses des Fire TV (`ip` ou `ip:port`), séparées par des virgules |
| `-data` | `~/.config/ion-firetv` (`$FIRETV_DATA`) | clé ADB et cache des TV (`tvs.json`) |
| `-poll` | `3s` | lecture de l'état |
| `-auth-wait` | `60s` | temps laissé pour accepter la clé sur la TV |

Pas de découverte automatique : le débogage ADB doit de toute façon être activé à la main sur
chaque clé, et l'adresse notée à ce moment.

## Appareils

Chaque Fire TV devient un appareil `firetv.<numéro de série>`, nommé d'après le nom donné dans
Paramètres > Ma Fire TV > À propos (modifiable ensuite dans Ion). Une TV éteinte ou
débranchée au démarrage reste déclarée grâce au cache `tvs.json`.

| Capacité | Attributs | Commandes |
| --- | --- | --- |
| `onoff` (catalogue) | `on` : écran allumé (ou économiseur d'écran) | `on` (réveil), `off` (veille), `toggle` |
| `media` (catalogue) | `state`, `title`, `artist`, `source` (nom de l'appli qui joue) | `play`, `pause`, `toggle`, `stop`, `next`, `previous` |
| `x-firetv.app` | `current` : appli au premier plan | `launch {app}` : la liste des applis installées est proposée dans l'éditeur |
| `x-firetv.remote` | | `key {key, repeat}` : touche de télécommande (`up`, `down`, `left`, `right`, `select`, `back`, `home`, `menu`, `settings`, `play_pause`, `rewind`, `fast_forward`, `volume_up`, `volume_down`, `mute`, `power`, `sleep`, `wakeup`), `repeat` de 1 à 20 ; `text {value}` : saisit un texte (recherche) |
| `x-firetv.adb` | `status` : `connected`, `unauthorized`, `offline` | |

`launch` réveille la TV avant d'ouvrir l'appli. Le titre en cours vient de la session média
Android de l'appli : Netflix, Prime Video, Spotify ou Plex le publient, d'autres applis non.

Exemples :

```sh
curl -X POST localhost:8080/api/devices/firetv.G4N0AB12345678/actions -d '{"cmd":"x-firetv.app.launch","args":{"app":"Netflix"}}'
curl -X POST localhost:8080/api/devices/firetv.G4N0AB12345678/actions -d '{"cmd":"x-firetv.remote.key","args":{"key":"down","repeat":3}}'
curl -X POST localhost:8080/api/devices/firetv.G4N0AB12345678/actions -d '{"cmd":"onoff.off"}'
```

## Limites actuelles

- **Volume** : la Fire TV règle le volume du téléviseur par HDMI-CEC ou infrarouge, elle ne le
  connaît pas. Les touches `volume_up`, `volume_down` et `mute` sont envoyées, mais il n'y a ni
  valeur de volume ni capacité `volume`.
- **Veille profonde** : `onoff.on` réveille la clé tant qu'elle garde le Wi-Fi en veille (cas
  par défaut). Après une coupure de courant, ou si la TV coupe l'alimentation USB de la clé,
  elle est injoignable et l'appareil passe `offline`.
- L'allumage et l'extinction du téléviseur lui-même passent par HDMI-CEC : il doit être activé
  sur la TV (Anynet+, Simplink, Bravia Sync…) et dans Paramètres > Affichage et sons > Contrôle
  des appareils HDMI CEC.
- État lu par sondage toutes les 3 s.
- Testé contre un adbd simulé qui vérifie l'authentification RSA et le format de clé Android ;
  à valider sur de vraies clés (les sorties `dumpsys` varient selon la version de Fire OS).
- Sécurité : avec le débogage ADB actif, toute machine du réseau local peut demander l'accès ;
  la TV demande alors confirmation à l'écran. Ne confirmez que la clé d'Ion.
