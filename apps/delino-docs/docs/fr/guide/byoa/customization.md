# Styles et textes

Vous pouvez modifier les couleurs et les textes des composants complets ou créer votre propre balisage à partir de composants sans styles.

## Couleurs et polices

`AgentSetup` et `RunView` suivent le mode clair ou sombre du système. Définissez des variables CSS sur un élément qui les englobe pour modifier leur apparence :

```css
:root {
  --byoa-color-scheme: light;
  --byoa-color-accent: #0b6e4f;
  --byoa-color-accent-hover: #095c42;
  --byoa-color-accent-graphic: #0b6e4f;
  --byoa-radius: 6px;
  --byoa-font: "Inter", sans-serif;
}
```

| Variable                                                                       | Utilisation                                                              |
| ------------------------------------------------------------------------------ | ------------------------------------------------------------------------ |
| `--byoa-color-scheme`                                                          | `light` ou `dark`. La valeur par défaut `light dark` suit le système.    |
| `--byoa-color-text`, `--byoa-color-text-muted`                                 | Texte principal et texte secondaire                                      |
| `--byoa-color-surface`                                                         | Arrière-plan                                                             |
| `--byoa-color-line`, `--byoa-color-border`                                     | Lignes de séparation entre les sections et bordures des contrôles        |
| `--byoa-color-neutral`, `--byoa-color-neutral-hover`                           | Boutons secondaires                                                      |
| `--byoa-color-accent`, `--byoa-color-accent-hover`, `--byoa-color-on-accent`   | Boutons principaux et leur texte                                         |
| `--byoa-color-accent-graphic`                                                  | Contour de focus et bouton radio sélectionné                             |
| `--byoa-color-selected`                                                        | Ligne de l’agent sélectionné                                             |
| `--byoa-color-success`                                                         | Lignes ajoutées dans une modification                                    |
| `--byoa-color-warning`                                                         | Bordure d’une demande d’autorisation                                     |
| `--byoa-color-danger`, `--byoa-color-danger-hover`, `--byoa-color-danger-text` | Bouton de déconnexion, erreurs et lignes supprimées                      |
| `--byoa-font`, `--byoa-font-mono`                                              | Polices. La police de texte par défaut est celle de votre application.   |
| `--byoa-radius`                                                                | Rayon des coins du conteneur extérieur. La valeur par défaut est `12px`. |

Pour définir une couleur pour chacun des modes clair et sombre, indiquez les deux valeurs : `--byoa-color-surface: light-dark(#fff, #111)`.

Toutes les règles du paquet se trouvent dans la couche de cascade `byoa`. Une règle de votre application qui n’appartient à aucune couche est prioritaire, sans `!important`. Si votre application utilise des couches, définissez leur ordre :

```css
@layer byoa, app;
```

## Textes {#text}

Les textes des composants sont en anglais. Passez `messages` à `ByoaProvider` pour les remplacer en totalité ou en partie. Certaines entrées sont des fonctions :

```tsx
import {
  AgentSetup,
  AgentState,
  ByoaProvider,
  defaultMessages,
  type Messages,
} from "@delino/byoa-react";
import { createTauriTransport } from "@delino/byoa-tauri";

const transport = createTauriTransport();

const german: Partial<Messages> = {
  setupTitle: "Agent auswählen",
  checkAgain: "Erneut prüfen",
  logIn: "Anmelden",
  agentStatus: (agent) => {
    switch (agent.state) {
      case AgentState.NotInstalled:
        return "Nicht installiert";
      case AgentState.LoggedOut:
        return "Nicht angemeldet";
      default:
        return defaultMessages.agentStatus(agent);
    }
  },
};

export function GermanSetup() {
  return (
    <ByoaProvider transport={transport} messages={german}>
      <AgentSetup />
    </ByoaProvider>
  );
}
```

Le type TypeScript `Messages` répertorie toutes les entrées. Conservez l’objet `messages` en dehors du composant.

Les libellés des options d’autorisation, par exemple **Allow once**, ne figurent pas dans `messages`. Ils proviennent de `byoa` ou de l’agent. Pour les traduire, gérez vous-même le rendu des options et choisissez un texte en fonction de `option.kind` : `ALLOW_ONCE`, `ALLOW_ALWAYS`, `REJECT_ONCE` ou `REJECT_ALWAYS`. Conservez le libellé d’origine pour `ALLOW_ALWAYS`, car il peut préciser ce qui est autorisé.

## Composants sans styles

Les groupes `Agent`, `Login`, `Setup` et `Run` proposent de petits composants qui intègrent le comportement et les attributs d’accessibilité, mais aucun style. Chaque composant génère un seul élément. Vous n’avez pas besoin de `styles.css` pour les utiliser.

```tsx
import { Agent, Login, Setup, useAgents } from "@delino/byoa-react";
import { useState } from "react";

export function AgentCards() {
  const { agents } = useAgents();
  const [selected, setSelected] = useState<number>();
  const problem = Setup.useCommandProblem();
  if (problem) {
    return (
      <p>
        {problem.title}. {problem.detail}
      </p>
    );
  }
  return (
    <Agent.List
      aria-label="Agents"
      className="cards"
      value={selected}
      onValueChange={setSelected}
    >
      {agents?.map((agent) => (
        <Agent.Root key={agent.agent} agent={agent} className="card">
          <label>
            <Agent.Radio /> <Agent.Name className="card-title" />
          </label>
          <Agent.Status />
          <Login.Trigger className="button" />
          <Login.Hint />
          <Login.DeviceCode />
          <Login.OpenPage className="button" />
          <Login.Cancel className="button" />
          <Login.LoginError />
          <Setup.InstallGuide>
            <Setup.Hint />
            <Setup.Command />
            <Setup.CopyCommand className="button" />
          </Setup.InstallGuide>
        </Agent.Root>
      ))}
      <Setup.Refresh className="button" />
    </Agent.List>
  );
}
```

Un composant n’affiche rien lorsqu’il n’a aucun rôle à jouer dans l’état actuel. Par exemple, `Login.DeviceCode` n’est visible que lors d’une connexion par code.

### Composants

| Composant                                                       | Rôle                                                                                                                      |
| --------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------- |
| `Agent.List`                                                    | Groupe de boutons radio, avec `value` et `onValueChange`. Donnez-lui un nom.                                              |
| `Agent.Root`                                                    | Un agent. Les composants de `Agent`, `Login` et `Setup` qu’il contient utilisent cet agent.                               |
| `Agent.Radio`, `Agent.Name`, `Agent.Status`                     | Sélection, nom et état de l’agent.                                                                                        |
| `Login.Trigger`                                                 | Lance la connexion. La propriété `method` permet de choisir une méthode.                                                  |
| `Login.Hint`, `Login.DeviceCode`                                | Instructions à suivre par l’utilisateur à ce stade et code à utiliser.                                                    |
| `Login.OpenPage`, `Login.CopyCode`, `Login.Cancel`              | Contrôles d’une connexion en cours.                                                                                       |
| `Login.LoginError`                                              | Erreur de la dernière connexion ou déconnexion.                                                                           |
| `Login.Logout`, `Login.LogoutHint`                              | Déconnexion. Affichez l’indication avant que l’utilisateur puisse sélectionner le bouton.                                 |
| `Login.CopyButton`                                              | Copie la valeur de la propriété `text`.                                                                                   |
| `Setup.InstallGuide`                                            | Contient la prochaine commande à exécuter dans un terminal pour installer, mettre à jour ou se connecter.                 |
| `Setup.Hint`, `Setup.Command`, `Setup.CopyCommand`              | Éléments du guide.                                                                                                        |
| `Setup.Refresh`                                                 | Recharge la liste des agents.                                                                                             |
| `Setup.useCommandProblem()`                                     | Titre, texte et commande en cas de problème avec `byoa` lui-même.                                                         |
| `Run.Root`                                                      | Contient une exécution. La propriété `run` est obligatoire.                                                               |
| `Run.Output`                                                    | Affiche chaque élément à l’aide de la fonction que vous lui passez comme enfant.                                          |
| `Run.Diff`                                                      | Modification au format unifié. Chaque ligne possède l’attribut `data-line` : `added`, `removed`, `position` ou `context`. |
| `Run.Permission`, `Run.PermissionTitle`, `Run.PermissionOption` | Demande d’autorisation, son titre et l’une de ses options.                                                                |
| `Run.Status`, `Run.Detail`, `Run.Cancel`                        | État, explication de la fin d’une exécution et contrôle permettant de l’arrêter.                                          |
| `Run.useCurrentRun()`, `Run.useToolTitle(call)`                 | Exécution du `Run.Root` le plus proche et titre d’un appel d’outil avec des chemins relatifs.                             |

### Exécutions gérées par votre application

`Run.PermissionOptions`, `Run.CancelButton` et `Run.Diff` fonctionnent aussi sans `ByoaProvider` ni `useRun`, par exemple pour afficher une exécution d’une session distante. Votre application gère alors la connexion et les erreurs.

- `Run.PermissionOptions` affiche un bouton pour chaque entrée de `options` et appelle `onAnswer` avec l’ID de l’option sélectionnée. Tous les boutons restent désactivés tant que la promesse renvoyée par `onAnswer` n’est pas réglée. Pour utiliser votre propre bouton, transmettez `renderButton`.
- `Run.CancelButton` affiche ses éléments enfants sous forme de bouton tant que `status` vaut `Starting`, `Running` ou `WaitingForPermission`, et appelle `onCancel` lorsque l’utilisateur le sélectionne.

### Changer d’élément

Chaque composant accepte les propriétés habituelles de son élément ainsi que la propriété `render`. La valeur de `render` est un élément ou une fonction qui reçoit les propriétés :

```tsx
import { Login, Run } from "@delino/byoa-react";
import type { ButtonHTMLAttributes } from "react";

function Button(props: ButtonHTMLAttributes<HTMLButtonElement>) {
  return <button {...props} className="my-button" />;
}

export const LoginTrigger = () => <Login.Trigger render={<Button />} />;

export const StopButton = () => (
  <Run.Cancel
    onClick={(event) => {
      if (!window.confirm("Stop the agent?")) event.preventDefault();
    }}
  />
);
```

Vos propriétés sont prioritaires et votre gestionnaire d’événements s’exécute en premier. S’il appelle `preventDefault()`, le composant n’effectue pas sa propre action.

### Appliquer des styles selon l’état

Les composants possèdent l’attribut `data-state`, ce qui vous permet d’utiliser des sélecteurs CSS :

| Composants                                                         | Valeurs de `data-state`                                                                                                             |
| ------------------------------------------------------------------ | ----------------------------------------------------------------------------------------------------------------------------------- |
| `Agent.Root`, `Agent.Radio`, `Agent.Name`, `Agent.Status`          | `not-installed`, `incompatible`, `logged-out`, `logging-in`, `ready`, `unknown`                                                     |
| `Login.Hint`, `Login.DeviceCode`, `Login.OpenPage`, `Login.Cancel` | `starting`, `browser`, `device-code`                                                                                                |
| `Run.Root`, `Run.Status`                                           | `idle`, `starting`, `running`, `waiting-for-permission`, `completed`, `refused`, `limit-reached`, `rejected`, `cancelled`, `failed` |

`Agent.Root` possède l’attribut `data-selected` lorsqu’il est sélectionné. `Run.PermissionOption` possède l’attribut `data-kind` : `allow-once`, `allow-always`, `reject-once` ou `reject-always`.

## Étapes suivantes

- [Hooks React](/fr/guide/byoa/react-hooks) fournissent le même état sous forme de valeurs simples.
- [Exécutions et autorisations](/fr/guide/byoa/runs) décrit ce qu’une demande d’autorisation doit afficher.
