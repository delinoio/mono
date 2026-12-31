# Réseau

Cette page explique à quelles destinations un bac à sable peut accéder, comment votre ordinateur se connecte à un bac à sable et quelles connexions votre pare-feu doit autoriser.

## Modes réseau d’un bac à sable {#modes}

Vous choisissez le mode lors de la création du bac à sable et vous ne pouvez pas le modifier par la suite.

| Mode             | CLI                  | Effet                                                                           |
| ---------------- | -------------------- | ------------------------------------------------------------------------------- |
| **Sortant**      | `--network outbound` | Le bac à sable peut établir des connexions à Internet. C’est le mode par défaut |
| **Aucun réseau** | `--network none`     | Le bac à sable ne dispose d’aucune interface réseau                             |

Les commandes et les opérations sur les fichiers fonctionnent dans les deux modes, car elles n’utilisent pas le réseau du bac à sable.

- Les bacs à sable Windows prennent uniquement en charge le mode `none`.
- Les bacs à sable Linux et macOS prennent en charge les deux modes sur tous les appareils capables de les exécuter.
- Utilisez `none` pour le code qui ne doit pas envoyer de données vers l’extérieur ou si vous souhaitez créer des instantanés incluant [l’état de la mémoire](/fr/guide/ownsand/snapshots-and-templates#contents).

Vous ne pouvez pas définir de liste d’adresses autorisées. Si un bac à sable ne doit accéder qu’à certains services, utilisez votre propre proxy ou pare-feu en dehors de l’appareil.

## Destinations inaccessibles à un bac à sable avec accès sortant {#blocked}

OwnSand bloque les destinations suivantes pour chaque bac à sable :

- toutes les adresses de l’appareil lui-même,
- les réseaux privés et locaux, tels que `10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`, `100.64.0.0/10`, `127.0.0.0/8` et `169.254.0.0/16`,
- les plages d’adresses de multidiffusion et les plages réservées, ainsi que les plages privées et locales d’IPv6,
- tous les réseaux auxquels l’appareil accède directement ou par une route autre que sa route par défaut. Cela inclut le réseau local et les réseaux derrière un VPN,
- sur un appareil Linux dont la version de l’agent est postérieure à la 0.4.3, chaque destination qu’une règle de routage IPv4 (`ip rule`) désigne et envoie vers une autre table de routage dotée de sa propre route par défaut,
- tous les autres bacs à sable.

Le blocage couvre également les adresses des services de métadonnées cloud telles que `169.254.169.254`. Si les routes de l’appareil changent, OwnSand adapte les règles. Il vérifie les routes toutes les 30 secondes. Si une vérification échoue sur un Mac ou un appareil Windows, ses bacs à sable n’ont plus de connexions sortantes jusqu’à ce qu’une vérification ultérieure réussisse. Un appareil Linux conserve les règles précédentes.

Un VPN qui fait passer tout le trafic de l’appareil par son tunnel ne bloque pas l’accès à Internet des bacs à sable. Les bacs à sable utilisent alors eux aussi ce tunnel.

**DNS :** un bac à sable utilise le serveur de noms de l’appareil via un service DNS fourni par OwnSand. Il peut donc résoudre les noms internes de votre réseau, mais il ne peut pas se connecter à des adresses privées.

## Aucune connexion entrante {#inbound}

Un bac à sable ne possède aucune adresse accessible depuis d’autres ordinateurs. OwnSand ne propose ni redirection de ports ni URL publique pour les bacs à sable. Pour tester un serveur dans un bac à sable, exécutez le client dans le même bac à sable avec `delino ownsand sandbox exec`.

## Comment votre ordinateur se connecte à un bac à sable {#connections}

La CLI et le SDK utilisent deux connexions :

1. **Contrôle :** ils appellent l’API OwnSand via HTTPS, par exemple pour créer un bac à sable.
2. **Données :** les commandes, leurs résultats et les fichiers transitent par une connexion à l’appareil.

Pour les données, ils tentent d’abord d’établir une connexion directe à l’appareil. Il s’agit d’un canal de données WebRTC chiffré sur UDP entre votre ordinateur et l’appareil. Les deux parties utilisent le service STUN d’OwnSand pour déterminer leurs adresses publiques. Sur la plupart des réseaux, il n’est pas nécessaire d’ouvrir de port entrant.

Si la connexion directe échoue, ils utilisent le relais. Le relais transmet les données via les serveurs de Delino en HTTPS. Delino peut traiter les données qui transitent par ce chemin, mais ne les stocke pas et ne les consigne pas dans les journaux. Le relais est [facturé au Gio](/fr/guide/accounts-billing/prices). Pour ne jamais l’utiliser, définissez `OWNSAND_TRANSPORT=peer-to-peer` pour la CLI, ou `ownsand.TransportPeerToPeer` dans le SDK Go.

## Règles de pare-feu {#firewall}

Un appareil a uniquement besoin de connexions sortantes :

| Destination                               | Port     | Utilisation                                                        |
| ----------------------------------------- | -------- | ------------------------------------------------------------------ |
| `ownsand-relay.api.delino.io`             | TCP 443  | Contrôle de l’appareil et relais. Obligatoire                      |
| `ownsand-relay.api.delino.io`             | UDP 3478 | STUN, pour les connexions directes                                 |
| Toutes                                    | UDP      | Connexions directes aux ordinateurs qui utilisent les bacs à sable |
| `releases.delino.io`                      | TCP 443  | Liste des versions de l’agent et image Linux pour `image install`  |
| `github.com` et `*.githubusercontent.com` | TCP 443  | Téléchargement des mises à jour de l’agent                         |
| `*.r2.cloudflarestorage.com`              | TCP 443  | Exportation et téléchargement des instantanés                      |
| Serveurs Apple                            | TCP 443  | Création d’une image macOS sans `--ipsw`                           |

Un ordinateur qui utilise des bacs à sable a besoin des connexions suivantes :

| Destination                   | Port     | Utilisation                                        |
| ----------------------------- | -------- | -------------------------------------------------- |
| `ownsand.api.delino.io`       | TCP 443  | API OwnSand. Obligatoire                           |
| `ownsand-relay.api.delino.io` | TCP 443  | Relais. Obligatoire si la connexion directe échoue |
| `ownsand-relay.api.delino.io` | UDP 3478 | STUN, pour les connexions directes                 |
| Toutes                        | UDP      | Connexions directes aux appareils                  |

Si vous bloquez UDP, tout fonctionne via le relais. Si l’appareil et l’ordinateur se trouvent sur le même réseau et que le trafic UDP est autorisé entre eux, les données restent sur ce réseau.

**HTTP/2 est indispensable.** La connexion de l’appareil à `ownsand-relay.api.delino.io` doit utiliser HTTP/2 de bout en bout. Un proxy qui déchiffre la connexion TLS et ne prend en charge que HTTP/1.1 ne fonctionne pas, et l’appareil reste hors ligne.

## Étapes suivantes

- [Sécurité et données](/fr/guide/ownsand/security) : ce que chaque composant d’OwnSand peut voir.
- [Dépannage](/fr/guide/ownsand/troubleshooting) : échecs de connexion.
