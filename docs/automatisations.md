# Format des automatisations

Une automatisation est un graphe de blocs en JSON, le format que produira l'éditeur visuel.
Le core la valide au chargement : un lien entre deux ports de types incompatibles est refusé,
comme un détrompeur.

```json
{
  "id": "bouton-prise",
  "name": "Appui long sur le bouton : bascule la prise",
  "mode": "single",
  "nodes": [
    {"id": "t", "type": "trigger.signal", "params": {"dev": "sim.button", "sig": "button.press", "match": {"kind": "long"}}},
    {"id": "a", "type": "action.call", "params": {"dev": "sim.plug", "cmd": "onoff.toggle"}}
  ],
  "links": [{"from": "t.out", "to": "a.in"}]
}
```

- `id` : minuscules, chiffres, `-` et `_` ; c'est aussi le nom du fichier.
- `mode` : que faire si un déclencheur arrive pendant une exécution. `single` (défaut) l'ignore,
  `restart` annule l'exécution en cours, `parallel` en lance une autre (10 au plus).
- `enabled` : `false` pour désactiver sans supprimer.
- `ui` sur un bloc : libre, réservé à l'éditeur (position, couleur…), ignoré par le moteur.

## Deux sortes de liens

- **Exécution** (type `exec`) : ce qui s'exécute ensuite. Tout part d'un déclencheur.
- **Données** : une valeur qui entre dans un port. Elle est calculée au moment où le bloc
  qui la lit s'exécute, en remontant les blocs de données.

Un port d'entrée de données non relié prend la valeur du paramètre de même nom s'il existe
(par exemple `"b": 50` sur `logic.compare`). Les cycles sont refusés.

## Types de ports

`exec`, `bool`, `number`, `string`, `any`. `any` se connecte à tout sauf `exec` ;
les autres types ne se connectent qu'à eux-mêmes.

## Blocs disponibles

| Type | Catégorie | Paramètres | Entrées | Sorties |
| --- | --- | --- | --- | --- |
| `trigger.attr` | déclencheur | `dev`, `attr`, `to`? | | `out`, `value`, `prev` |
| `trigger.signal` | déclencheur | `dev`, `sig`, `match`? | | `out`, `data`, `data.<champ>` |
| `trigger.node` | déclencheur | `node`, `online`? | | `out`, `online` |
| `trigger.time` | déclencheur | `at` (HH:MM), `days`? (1 = lundi … 7) | | `out` |
| `trigger.interval` | déclencheur | `every` (ms, 1000 au moins) | | `out` |
| `data.attr` | donnée | `dev`, `attr` | | `value`, `known` |
| `data.const` | donnée | `value` | | `value` |
| `data.get` | donnée | `key` | `obj` | `value` |
| `data.now` | donnée | | | `hour`, `minute`, `weekday` |
| `logic.compare` | logique | `op` (`==` `!=` `<` `<=` `>` `>=`) | `a`, `b` | `result` |
| `logic.and`, `logic.or` | logique | | `a`, `b` | `result` |
| `logic.not` | logique | | `a` | `result` |
| `logic.time_between` | logique | `from`, `to` (HH:MM, peut passer minuit) | | `result` |
| `math.op` | calcul | `op` (`+` `-` `*` `/` `min` `max`) | `a`, `b` | `result` |
| `flow.if` | flux | | `in`, `cond` | `then`, `else` |
| `flow.delay` | flux | `ms` | `in`, `ms` | `out` |
| `action.call` | action | `dev`, `cmd`, `args`?, `ttl`? | `in`, `arg.<nom>` | `out`, `error`, `err` |
| `action.log` | action | `msg` | `in`, `value` | `out` |

`action.call` accepte des entrées dynamiques `arg.<nom>` : un lien vers `on.arg.value`
fournit l'argument `value` de la commande. La sortie `error` s'exécute si l'appareil refuse
ou ne répond pas, avec le message dans `err`.

`trigger.signal` a de même une sortie `data.<champ>` par champ du signal : `t.data.name` donne
le nom de l'appareil arrivé avec `x-bbox.lan.joined`.

## Objets réels

L'éditeur lit les objets, attributs, commandes et signaux du core (`GET /api/devices`) :
glisser un objet de la colonne de gauche sur le canevas propose ce qu'il sait faire, et
Maj+A cherche aussi dans les objets. « Essayer » envoie tout de suite la commande du bloc.

`POST /api/automations/check` compare un graphe aux objets connus, sans rien enregistrer, et
renvoie la liste des écarts `{node, param, code, msg}` : `unknown_device`, `device_offline`,
`unknown_attr`, `unknown_cmd`, `unknown_signal`, `unknown_node`, `missing_arg`, `bad_value`.
Ce sont des avertissements : l'enregistrement reste possible, un objet peut n'apparaître
qu'une fois son connecteur lancé.

La liste à jour, avec les ports typés et les catégories (une couleur par catégorie dans
l'éditeur), est servie par `GET /api/node-types`.
