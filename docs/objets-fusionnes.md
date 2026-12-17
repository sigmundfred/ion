# Objets vus par plusieurs connecteurs

Un même appareil peut remonter par plusieurs connecteurs : une prise Wi-Fi est un objet Tuya
(marche, puissance), un client du Deco (présence, bande Wi-Fi, Deco de rattachement) et un hôte
de la Bbox (présence, IP). Le core peut les réunir en **un seul objet**. Les connecteurs n'en
savent rien : comme les noms et les pièces, la fusion est gardée par le core dans `home.json`.

## Ce que voit le reste d'Ion

- L'objet garde l'identifiant d'un de ses appareils techniques (en général celui qui apporte la
  domotique, par exemple `tuya.bf02`) et réunit leurs capacités. Si deux appareils déclarent la
  même capacité, c'est le premier qui compte : l'objet lui-même, puis les autres dans l'ordre
  de la fusion.
- `GET /api/devices` ne montre plus que l'objet ; il porte la liste `members` (appareil
  technique, connecteur, capacités apportées, présent ou non). Il reste visible tant qu'un de
  ses connecteurs le déclare.
- Une commande est envoyée au connecteur qui apporte la capacité (`onoff.on` à Tuya, par exemple).
- Les événements, l'historique, le tableau de bord et les automatisations voient l'objet. Une
  automatisation écrite pour l'identifiant d'un appareil fusionné continue de marcher : les
  événements portent l'objet dans `dev` et l'appareil d'origine dans `from`, et les commandes
  envoyées à cet identifiant vont à l'objet.
- Au moment de la fusion, le nom, la pièce, les tuiles du tableau de bord et les données
  historisées de l'appareil rattaché passent à l'objet (sauf si l'objet a déjà un nom ou une
  pièce). Les mesures déjà écrites dans InfluxDB restent sous l'ancien identifiant.

## Propositions par adresse MAC

Le core propose de fusionner les objets qui partagent une adresse MAC. Il la lit dans le champ
`mac` du meta (protocole), ou à défaut dans un attribut `<capacité>.mac`.

| Connecteur | Adresse MAC |
| --- | --- |
| `ion-bbox`, `ion-deco` | celle de chaque appareil du réseau et de chaque Deco |
| `ion-tuya` | informations d'usine du cloud Tuya (`/v1.0/iot-03/devices/factory-infos`), demandées une fois par appareil et gardées dans `tuya-state.json` ; les sous-appareils Zigbee n'en ont pas. Si le projet cloud n'a pas accès à cette API, il n'y a simplement pas de proposition |

Pour une proposition, l'objet est celui qui a le plus de capacités domotiques (celles du
catalogue, et celles qui ont des commandes) ; l'autre lui est rattaché.

Dans l'interface, l'espace **Objets** affiche les propositions en haut de la liste
(« Même appareil ? » : *Fusionner* ou *Non*). Le détail d'un objet liste ses connecteurs, avec
*Dissocier* pour chacun (et *Tout dissocier* pour l'objet lui-même), et offre *Associer à…*
pour les cas que la MAC ne couvre pas (Zigbee, objets derrière un pont, appareils à MAC
aléatoire comme les téléphones).

Un refus (*Non*) ou une dissociation est retenu dans `home.json` (`not_same`) : la paire n'est
plus proposée, jusqu'à une fusion manuelle.

## API

| Méthode et chemin | Rôle |
| --- | --- |
| `GET /api/links/suggestions` | paires `{"obj","obj_name","dev","dev_name","mac"}` à proposer |
| `POST /api/devices/{obj}/links` | `{"dev":"deco.a4cf12f84210"}` rattache `dev` à l'objet `obj` (ou à l'objet dont `obj` fait partie) ; si `dev` était lui-même un objet, ses appareils suivent |
| `POST /api/devices/{id}/unlink` | sort l'appareil `id` de son objet ; sur l'objet lui-même, sépare tout |
| `POST /api/links/dismiss` | `{"a":"…","b":"…"}` : ces deux appareils sont différents |

## Dans `home.json`

```json
"groups": { "tuya.bf02": ["deco.a4cf12f84210", "bbox.a4cf12f84210"] },
"not_same": [["bbox.0c8268aa01f2", "tuya.bf05"]]
```
