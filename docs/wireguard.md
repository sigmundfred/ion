# Serveur WireGuard : `ion-wireguard`

`ion-wireguard` expose un serveur WireGuard dans Ion : un objet pour le serveur, et un objet par
tunnel avec son état en direct. Depuis la page du serveur, on crée un tunnel (configuration du
client et QR code affichés une fois), on en supprime, on les désactive et les réactive, sans
redémarrer l'interface : les autres tunnels gardent leur session.

Il est fait pour le conteneur `linuxserver/wireguard` de la MXQ Pro, mais marche aussi avec
WireGuard installé directement (`-config /etc/wireguard/wg0.conf`).

## Où le lancer

Sur la machine du serveur. Le conteneur est en `network_mode: host` : l'interface `wg0` est
visible de la machine elle-même. Deux façons :

- **binaire natif** (conseillé) : `ion-wireguard-linux-arm64` lancé en root (ou avec
  `CAP_NET_ADMIN`), qui lit et écrit le volume `/config` du conteneur ;
- **second conteneur** : `network_mode: host`, `cap_add: [NET_ADMIN]` et le même volume.

```sh
sudo ./ion-wireguard -broker tcp://192.168.10.5:1883 -config /armbian/wireguard/config
```

```ini
# /etc/systemd/system/ion-wireguard.service
[Unit]
Description=Ion, serveur WireGuard
After=docker.service network-online.target

[Service]
ExecStart=/usr/local/bin/ion-wireguard -broker tcp://192.168.10.5:1883 -config /armbian/wireguard/config
Restart=always

[Install]
WantedBy=multi-user.target
```

| Option | Rôle |
| --- | --- |
| `-config` (`WG_CONFIG`) | dossier `/config` du conteneur (qui contient `wg_confs/` et les `peer_*/`), ou chemin de `wg0.conf` |
| `-iface` (`WG_IFACE`) | interface, `wg0` |
| `-endpoint` (`WG_ENDPOINT`) | adresse publique `hôte:port` écrite dans les nouvelles configurations ; vide = reprise d'un `peer_*/peer_*.conf` existant |
| `-dns` (`WG_DNS`), `-allowed-ips` (`WG_ALLOWED_IPS`) | DNS et routes des nouveaux clients ; vides = repris d'un client existant (donc le même split tunnel), sinon l'adresse du serveur et `0.0.0.0/0, ::/0` |
| `-subnet` | réseau du tunnel ; vide = l'adresse du serveur en /24 (`10.13.13.0/24`) |
| `-poll` | lecture de l'interface, 10 s |
| `-connected-within` | un tunnel est connecté si sa dernière poignée de main a moins de 3 min (WireGuard la renouvelle toutes les 2 min tant que du trafic passe) |
| `-read-only` | supervision seule : aucune commande de création, suppression ou activation |
| `-simulate` | aucune vraie interface : un serveur en mémoire, configuration dans `-config` (`./wireguard-sim` par défaut), pour essayer l'interface sur le Mac. `./dev.sh wireguard` le lance ainsi tant que `WG_CONFIG` n'est pas dans `dev.env` |

## Objets

| Objet | Données | Commandes |
| --- | --- | --- |
| `wireguard.wg0` (serveur) | `x-wireguard.server` : interface active, port, clé publique, adresse dans le tunnel, adresse publique, nombre de tunnels, tunnels actifs, connexions en cours, trafic total (Mo), erreur | `x-wireguard.peers.create {name, public_key?, ip?, allowed_ips?, dns?}`, `delete {name}`, `enable {name}`, `disable {name}`, `config {name}` |
| `wireguard.peer-<nom>` (tunnel) | `x-wireguard.peer` : nom, adresse dans le tunnel, clé publique, activé, connecté, dernière poignée de main, adresse du client, reçu et envoyé (Mo) ; signaux `connected` et `disconnected` | `enable`, `disable` |

Un tunnel connecté veut dire « dehors » : on peut associer le tunnel `iphone` à l'objet du
téléphone (*Associer à…* dans l'espace Objets) et s'en servir comme présence dans les
automatisations, avec les signaux `connected` et `disconnected`.

## Ce que fait chaque commande

- **Création** : nom en lettres et chiffres (la règle du conteneur), adresse libre suivante du
  réseau (ou `ip`), paire de clés et clé partagée générées. Le connecteur écrit le dossier
  `peer_<nom>/` comme le conteneur (configuration, QR code, clés), ajoute le pair à `wg0.conf`
  et l'applique à l'interface. La configuration et le QR code reviennent dans la réponse de la
  commande, affichés une fois par l'interface.
  Avec `public_key` (clé générée par l'appareil), Ion ne voit jamais la clé privée : la
  configuration rendue a une ligne `PrivateKey` à compléter sur l'appareil, et pas de QR code.
- **Configuration** (`config`) : rend la configuration enregistrée dans `peer_<nom>/`, avec son
  QR code, pour configurer un nouvel appareil.
- **Désactivation** : le bloc du pair reste dans `wg0.conf`, commenté par `#ion-disabled `, et
  le pair est retiré de l'interface. La réactivation le remet tel quel.
- **Suppression** : le pair est retiré de `wg0.conf` et de l'interface ; le dossier `peer_<nom>/`
  part dans `.ion-trash/` (pas effacé).

Avant chaque écriture, la version précédente est gardée dans `wg0.conf.ion-bak`.

## Sécurité

- La clé privée d'un client ne passe que dans la réponse à la commande `create` ou `config`
  (rendue au seul demandeur, jamais gardée par le core, ni historisée, ni diffusée aux autres
  clients de l'API). Elle traverse le broker MQTT du LAN : activer le fichier d'authentification
  du core (`-auth`) pour qu'aucun autre client ne puisse s'abonner.
- Créer un tunnel ouvre le réseau. L'API n'a pour l'instant qu'un jeton unique : toute
  personne qui l'a peut le faire. Lancer avec `-read-only` si l'interface n'est pas protégée.
  Des jetons à portée (lecture seule, administration) restent à faire.

## Points d'attention

- Si la variable `PEERS` du conteneur change, l'image régénère `wg0.conf` à partir de cette
  liste : les tunnels créés par Ion en sortiraient (leurs dossiers `peer_*` restent). Ne plus
  toucher à `PEERS`, ou y reporter les noms créés depuis Ion.
- Les tunnels ajoutés à la main sur l'interface (`wg set`) et absents de `wg0.conf` apparaissent
  comme `inconnu…`, sans commandes.
