# Démarrer et arrêter les connecteurs

La page **Connecteurs** de l'interface a des boutons **Démarrer**, **Arrêter** et **Redémarrer**.
Deux mécanismes, selon l'endroit où tourne le connecteur.

## Sur la machine du core : le core lance les connecteurs

Le core connaît les connecteurs `ion-*` posés **à côté de son exécutable** (`bin/` en
développement) : sim, tuya, bbox, deco, sonos, firetv, esphome, meteo, camera, zwave, agent,
wireguard. Il peut les lancer comme processus enfants :

- **Démarrer** lance le binaire avec les arguments de `ION_<NOM>_ARGS` (comme dev.sh) et
  l'environnement du core (donc `dev.env` quand le core est lancé par dev.sh). `ION_BROKER`
  pointe sur le broker du core si l'environnement ne le donne pas.
- **Arrêter** envoie une interruption (Ctrl-C), puis tue le processus après 5 s.
- Un connecteur qui s'arrête tout seul est relancé après 2 s, 4 s, 8 s… (1 min au plus).
  Après 5 arrêts rapides de suite, il reste arrêté (état « en échec ») ; le lien
  **journal** de sa carte montre ses 300 dernières lignes.
- Quand le core s'arrête, il arrête les connecteurs qu'il a lancés.

Un connecteur lancé par `./dev.sh` (ou à la main) n'appartient pas au core : sa carte propose
**Arrêter** et **Relancer depuis le core** (arrêt par le protocole, puis lancement par le
core, qui le gère ensuite). **Démarrer** est refusé tant qu'il tourne ailleurs.

### Fichier connectors.json (facultatif)

Option `-connectors` du core (défaut `connectors.json` dans le dossier courant ; `off` =
pas de superviseur). Sans fichier, les valeurs par défaut ci-dessus s'appliquent. Le fichier
les modifie, nom par nom :

```json
{
  "connectors": [
    { "name": "meteo", "autostart": true },
    { "name": "tuya", "disabled": true },
    { "name": "camera", "args": ["-http", ":8091"], "env": { "CAMERA_STORE": "camera-store.json" } },
    { "name": "maison", "bin": "/opt/ion/ion-maison", "node": "maison" }
  ]
}
```

`autostart` lance le connecteur avec le core ; `node` est l'identifiant de nœud qu'il annonce
(défaut : le nom ; `host-<machine>` pour agent). `"defaults": false` à la racine ne garde que
les connecteurs du fichier.

## Sur une autre machine : arrêt par le protocole

Un connecteur distant (ion-agent sur la MXQ…) reçoit le message de service `stop`
(`ion/v1/sys/<node>`, `{"t":"stop"}`) et se termine proprement. Tous les connecteurs Go le
gèrent (SDK `pkg/connector`, fonctionnalité `stop` du manifeste) ; le dongle Zigbee et les
ESP32 ne le déclarent pas, leur carte n'a donc pas de bouton Arrêter.

Le core ne peut pas relancer un connecteur distant : il faut le relancer sur sa machine.
Attention à systemd : avec `Restart=always`, un connecteur arrêté repart aussitôt ; préférez
`Restart=on-failure` (l'arrêt demandé sort avec le code 0).

## Dernière réception de chaque objet

Chaque objet porte la date du dernier message que son connecteur a reçu de lui,
même quand aucune valeur ne change (réponse à une interrogation, battement de cœur,
rapport identique au précédent). L'interface l'affiche dans la liste des objets
(« il y a 3 min ») et en tête du tableau « Données » du détail ; pour un objet
fusionné, la date la plus récente de ses membres, et celle de chaque membre dans
la liste des connecteurs.

- **SDK Go** : `node.Seen(local)` à chaque message reçu de l'appareil (à appeler
  avant `SetAttrs`). La date part dans le champ `seen` de l'état retenu, republié au
  plus une fois toutes les 15 s par objet (`connector.SeenEvery`), le dernier appel
  n'étant jamais perdu. Elle survit donc au redémarrage du core. Le manifeste
  déclare la feature `seen`. Les bridges appellent `connector.MarkSeen(sink, local)`.
- **Core** : `seen` (ms Unix) sur chaque objet de `GET /api/devices`, événement SSE
  `device.seen` (`dev`, `ts`, `from` pour un membre d'objet fusionné). Ni historisé,
  ni déclencheur d'automatisation.
- **Nœuds sans la feature** (dongle Zigbee, composant ESP32) : le core date la
  réception à chaque event `attr` ou `signal` reçu de l'objet.

Ce qui compte comme une réception, par connecteur :

| Connecteur | Réception |
|---|---|
| Bbox, Deco | réponse de la box / du module ; un hôte quand la box le voit connecté |
| Tuya | message temps réel (Pulsar) avec des valeurs, ou passage en ligne |
| Sonos | réponse à l'état de lecture ou au volume |
| Fire TV | réponse ADB à l'interrogation |
| ESPHome | tout message de la carte (vaut pour tous ses objets) |
| Z-Wave | valeur mise à jour, notification, réveil, retour en vie du nœud |
| Caméras | réponse RTSP au contrôle, image fixe, ou flux en cours |
| Météo | prévisions reçues d'Open-Meteo |
| Agent | chaque relevé de la machine |
| WireGuard | interface lue (serveur) ; octets reçus du pair depuis le relevé précédent |
