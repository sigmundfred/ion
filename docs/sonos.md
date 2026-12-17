# Connecteur Sonos (`ion-sonos`)

Pilote les enceintes Sonos du réseau local par leur interface UPnP (port 1400), sans compte
Sonos ni cloud. Un seul processus gère tout le foyer ; il peut tourner sur la même machine que
le core ou sur une autre du même réseau que les enceintes. Environ 10 Mo de RAM.

## Lancer

```sh
make build
./bin/ion-sonos -broker tcp://192.168.1.10:1883          # cherche les enceintes par SSDP
./bin/ion-sonos -hosts 192.168.1.30,192.168.1.31 -no-discovery   # adresses données à la main
```

Une seule adresse suffit avec `-hosts` : la topologie de n'importe quelle enceinte liste les
autres. Utilisez-la quand le multicast ne passe pas (Docker sans `--network host`, VLAN, Wi-Fi
invité).

| Option | Défaut | Rôle |
| --- | --- | --- |
| `-broker` | `tcp://127.0.0.1:1883` (`$ION_BROKER`) | broker MQTT du core |
| `-node` | `sonos` | identifiant du nœud |
| `-password` | `$ION_PASSWORD` | mot de passe du nœud si le core a un fichier `-auth` |
| `-hosts` | `$SONOS_HOSTS` | adresses d'enceintes séparées par des virgules |
| `-no-discovery` | `false` | pas de recherche SSDP |
| `-poll` | `2s` | lecture de l'état (lecture en cours, volume) |
| `-refresh` | `30s` | relecture des groupes et des favoris |

## Appareils

Chaque pièce Sonos visible devient un appareil `sonos.RINCON_…`, nommé et rangé d'après le nom
de la pièce Sonos (modifiable ensuite dans Ion). Une paire stéréo ou un home cinéma
(barre, caisson, surrounds) forme un seul appareil.

| Capacité | Attributs | Commandes |
| --- | --- | --- |
| `media` (catalogue) | `state` (`playing`, `paused`, `stopped`, `transitioning`), `title`, `artist`, `album`, `art` (URL de la pochette), `source` (`spotify`, `radio`, `tv`, `line-in`, `airplay`, `library`, `stream`) | `play`, `pause`, `toggle`, `stop`, `next`, `previous` |
| `volume` (catalogue) | `value` (0-100), `muted` | `set {value}`, `step {delta}`, `mute`, `unmute` |
| `x-sonos.favorite` | | `play {name}` : lance un favori « Mes Sonos » (la liste est proposée dans l'éditeur) |
| `x-sonos.group` | `coordinator` (appareil qui pilote le groupe) | `join {target}` (appareil ou nom de pièce), `leave` |

Une enceinte groupée reprend l'état de lecture de son groupe, et ses commandes `media.*` sont
envoyées au coordinateur du groupe. Le volume reste propre à chaque enceinte. `pause` sur une
radio ou la TV, que Sonos refuse, devient `stop`.

Exemples :

```sh
curl -X POST localhost:8080/api/devices/sonos.RINCON_XXXX/actions -d '{"cmd":"x-sonos.favorite.play","args":{"name":"FIP"}}'
curl -X POST localhost:8080/api/devices/sonos.RINCON_XXXX/actions -d '{"cmd":"volume.step","args":{"delta":-5}}'
curl -X POST localhost:8080/api/devices/sonos.RINCON_YYYY/actions -d '{"cmd":"x-sonos.group.join","args":{"target":"Salon"}}'
```

## Limites actuelles

- L'état est lu par sondage (toutes les 2 s) et non par abonnement UPnP : simple et léger, mais
  un changement fait depuis l'application Sonos apparaît avec jusqu'à 2 s de retard.
- Pas encore d'annonces vocales (lecture d'un son par-dessus la musique), de gestion de la file
  d'attente, ni des réglages audio (basses, aigus, loudness, mode nuit).
- Testé contre une enceinte simulée qui reproduit les réponses UPnP de Sonos ; à valider sur
  les vraies enceintes.
