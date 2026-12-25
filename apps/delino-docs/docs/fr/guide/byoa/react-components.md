# Composants React

Le package `@delino/byoa-react` propose deux composants complets : `AgentSetup` répertorie les agents et guide l’utilisateur jusqu’à ce qu’un agent soit prêt, et `RunView` affiche une exécution. Les deux nécessitent `ByoaProvider`.

## Installation

```sh
npm install @delino/byoa-react
```

Le package nécessite React 19. Il ne dépend pas de Tauri. Vous lui fournissez une connexion, par exemple `createTauriTransport()` de `@delino/byoa-tauri`.

Importez les styles une seule fois :

```ts
import "@delino/byoa-react/styles.css";
```

## ByoaProvider

`ByoaProvider` ouvre une seule connexion à `byoa` et la partage avec tous les composants et hooks qui se trouvent sous lui dans l’arborescence.

```tsx
import { ByoaProvider } from "@delino/byoa-react";
import { createTauriTransport } from "@delino/byoa-tauri";
import { openUrl } from "@tauri-apps/plugin-opener";
import type { ReactNode } from "react";

const transport = createTauriTransport();
const client = { name: "my-app", version: "1.4.0" };
const openPage = (url: string) => void openUrl(url);

export function Agents({ children }: { children: ReactNode }) {
  return (
    <ByoaProvider transport={transport} client={client} openUrl={openPage}>
      {children}
    </ByoaProvider>
  );
}
```

| Propriété        | Type                    | Valeur par défaut   | Rôle                                                                                                                                                                    |
| ---------------- | ----------------------- | ------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `transport`      | `Transport`             | Obligatoire         | La connexion à `byoa`. Un nouvel objet ferme la connexion et en ouvre une autre. Créez-le donc en dehors du composant.                                                  |
| `client`         | `{ name?, version? }`   | Vide                | Le nom et la version de votre application, pour le journal de `byoa`. Une nouvelle valeur ouvre une nouvelle connexion.                                                 |
| `openUrl`        | `(url: string) => void` | `window.open`       | Ouvre une page de connexion. `window.open` n’a aucun effet dans une fenêtre Tauri. Définissez donc cette propriété dans ce cas.                                         |
| `messages`       | `Partial<Messages>`     | Anglais             | Remplace le [texte](/fr/guide/byoa/customization#text).                                                                                                                 |
| `platform`       | `Platform`              | Plateforme actuelle | Sélectionne les commandes d’installation : `Platform.MacOS`, `Platform.Linux` ou `Platform.Windows`.                                                                    |
| `installCommand` | `string`                | Aucune              | Une commande qui installe `byoa`. Le composant de configuration l’affiche lorsque `byoa` est absent. Elle est inutile si vous distribuez `byoa` avec votre application. |

`openUrl` ne reçoit que des URL en `https`, et uniquement après que l’utilisateur a sélectionné un bouton.

## AgentSetup

`AgentSetup` répertorie tous les agents sous forme de boutons radio. L’utilisateur ne peut sélectionner qu’un agent prêt à l’emploi. Pour les autres agents, l’étape suivante s’affiche sur la ligne de chacun, sans boîte de dialogue.

```tsx
import { AgentId, AgentSetup } from "@delino/byoa-react";
import { useState } from "react";

function storedAgent(): AgentId | undefined {
  const value = Number(localStorage.getItem("agent"));
  return value in AgentId && value !== AgentId.UNSPECIFIED ? value : undefined;
}

export function AgentSettings() {
  const [agent, setAgent] = useState(storedAgent);
  return (
    <AgentSetup
      value={agent}
      onValueChange={(next) => {
        setAgent(next);
        localStorage.setItem("agent", String(next));
      }}
    />
  );
}
```

| Propriété       | Type                       | Rôle                                                                       |
| --------------- | -------------------------- | -------------------------------------------------------------------------- |
| `value`         | `AgentId`                  | L’agent sélectionné. Sans cette propriété, le composant gère la sélection. |
| `defaultValue`  | `AgentId`                  | La sélection initiale, si vous ne définissez pas `value`.                  |
| `onValueChange` | `(agent: AgentId) => void` | Fonction appelée lorsque l’utilisateur sélectionne un agent.               |
| `className`     | `string`                   | Une classe supplémentaire pour l’élément racine.                           |

`AgentId` est une énumération dont les valeurs sont `CODEX`, `CLAUDE_CODE`, `GROK`, `ANTIGRAVITY` et `OPENCODE`. BYOA n’enregistre pas la sélection. Lorsqu’un agent sélectionné n’est plus prêt, `value` ne change pas, mais le composant n’affiche plus aucun bouton sélectionné.

### Ce que voit l’utilisateur

| État de l’agent       | Texte                                                                            | Commandes                                                                                                    |
| --------------------- | -------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------ |
| Prêt                  | Le forfait et le compte, `Subscription`, `API key` ou `Ready`                    | Le bouton radio. **Se déconnecter** pour Codex, Grok et Antigravity.                                         |
| Non installé          | Non installé                                                                     | **Configurer** affiche la commande d’installation, **Copier** et **Vérifier à nouveau**.                     |
| Version trop ancienne | La version 0.150.0 est trop ancienne. Passez à la version 0.160.0 ou ultérieure. | **Mettre à jour** affiche la commande de mise à jour.                                                        |
| Déconnecté            | Non connecté                                                                     | **Se connecter** lance la connexion. Pour Claude Code, ce bouton affiche la commande `claude auth login`.    |
| Connexion en cours    | En attente de votre connexion                                                    | **Ouvrir la page de connexion**, **Annuler** et, pour une connexion par code, le code et **Copier le code**. |
| Inconnu               | L’état de la connexion est inconnu                                               | Aucune. **Vérifier à nouveau**, en haut de la liste, permet de consulter à nouveau l’état.                   |

- **Se déconnecter** indique d’abord que la déconnexion s’applique aussi au terminal et aux autres applications. L’utilisateur doit la confirmer ou sélectionner **Rester connecté**.
- Le composant ne se met pas à jour automatiquement lorsque l’utilisateur installe un agent ou s’y connecte dans un terminal. L’utilisateur doit sélectionner **Vérifier à nouveau**.
- Lorsque `byoa` lui-même rencontre un problème, le composant affiche le problème à la place de la liste : **BYOA n’est pas installé**, **BYOA doit être mis à jour** ou **BYOA s’est arrêté**.

## RunView

`RunView` affiche une seule exécution. Il n’affiche rien avant la première exécution. Votre application fournit le champ de saisie du prompt et lance l’exécution à l’aide du hook `useRun`.

```tsx
import { type AgentId, RunView, useRun } from "@delino/byoa-react";

export function Explain({
  agent,
  directory,
}: {
  agent: AgentId;
  directory: string;
}) {
  const run = useRun();
  return (
    <>
      <button
        type="button"
        onClick={() =>
          run.start({
            agent,
            prompt: "Explain this project",
            workingDirectory: directory,
          })
        }
      >
        Explain
      </button>
      <RunView run={run} />
    </>
  );
}
```

| Propriété       | Type                          | Rôle                                                                                                       |
| --------------- | ----------------------------- | ---------------------------------------------------------------------------------------------------------- |
| `run`           | `RunResult`                   | Le résultat de `useRun`.                                                                                   |
| `renderMessage` | `(text: string) => ReactNode` | Affiche le texte de l’agent, par exemple au format Markdown. Par défaut, le texte s’affiche en texte brut. |
| `className`     | `string`                      | Une classe supplémentaire pour l’élément racine.                                                           |

Le composant affiche les éléments suivants :

- Le texte de l’agent et son raisonnement dans une section **Raisonnement** repliée par défaut.
- Chaque appel d’outil avec son état, ses modifications et sa sortie. Les chemins situés dans le répertoire de travail sont relatifs.
- Chaque demande d’autorisation en attente, avec la commande ou les fichiers, les modifications, le motif et les options proposées par l’agent. La demande disparaît une fois la réponse donnée.
- L’état de l’exécution, une explication en cas d’échec et le bouton **Arrêter** tant que l’exécution est en cours.

**Avertissement :** Le texte d’un agent ne doit pas être considéré comme fiable. Il peut contenir des éléments provenant de fichiers et de pages web. Si vous utilisez `renderMessage` avec Markdown, interdisez le HTML brut ou assainissez le résultat.

## Accessibilité

- Les touches fléchées permettent de passer d’un agent à l’autre grâce aux boutons radio natifs.
- Un lecteur d’écran annonce chaque changement d’état.
- Une nouvelle demande d’autorisation ne déplace pas le focus. Lorsqu’une commande qui a le focus disparaît, le focus passe à sa ligne ou à l’exécution.
- Les styles par défaut assurent un rapport de contraste du texte d’au moins 4,5:1 en mode clair comme en mode sombre.

## Étapes suivantes

- [Hooks React](/fr/guide/byoa/react-hooks) permet d’accéder au même état sans balisage.
- [Styles et texte](/fr/guide/byoa/customization) permet de modifier l’apparence et la langue.
