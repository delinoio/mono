# Flux de travail TypeScript

Choisissez TypeScript dans l’éditeur et sélectionnez un profil de session de développement Linux. Son image doit contenir SJE, le moteur qui exécute le code du flux de travail, dans `/usr/local/bin/sje`. Utilisez un seul module qui commence par l’export par défaut d’une fonction asynchrone. Seuls des commentaires peuvent le précéder : placez donc les types et les fonctions auxiliaires après. L’exécuteur fournit directement les fonctions et supprime les types sans les vérifier. N’importez pas de paquets et ne vous appuyez pas sur les variables globales de Node.js.

## Demander une approbation avant d’exécuter des commandes

Enregistrez ce flux de travail et lancez-le avec `{"label":"test runner"}`. Refusez la demande d’approbation pour tester la sortie anticipée. Acceptez-la lors d’une deuxième exécution pour voir deux étapes dans le même groupe.

```ts
export default async function workflow(input: { label: string }) {
  const allowed = await approval("Inspect", `Read system details for ${input.label}?`);
  if (!allowed) return { skipped: true };
  const [system, cpu] = await Promise.all([
    command("System", ["uname", "-s"], { group: "Host" }),
    command("Architecture", ["uname", "-m"], { group: "Host" }),
  ]);
  return { system: system.stdout, cpu: cpu.stdout };
}
```

Chaque commande s’exécute dans une session éphémère. Transmettez les résultats explicitement plutôt que de vous attendre à ce que la commande suivante retrouve un fichier sur le même disque.

## Référence des fonctions

- `command(name, argv)` renvoie `exitCode`, `stdout` et `stderr`. Indiquez l’exécutable en premier.
- `agent(name, prompt)` renvoie `text` et un `sessionId` SandCrew.
- `approval(name, prompt)` renvoie `true` ou `false`. Gérez les deux cas.
- `sleep(ms)` renvoie `null` une fois le délai écoulé. Indiquez une durée comprise entre 0 et 365 jours, exprimée en millisecondes entières.
- `waitForEvent(event)` renvoie les données JSON que le propriétaire fournit à l’étape en attente.

Chaque appel accepte un objet d’options en dernier argument. `group` attribue un libellé aux étapes liées. `parent` correspond au numéro d’un appel antérieur, la numérotation commençant à 1. `retries` autorise de 0 à 10 tentatives supplémentaires, avec une valeur par défaut de 0. N’utilisez les nouvelles tentatives que si vous pouvez répéter l’opération sans risque.

Utilisez `await` pour chaque opération. Les appels lancés ensemble forment un lot de 128 opérations au maximum. Une exécution autorise 1 024 opérations. Les noms d’étapes, les groupes et les libellés d’événements sont limités à 256 octets UTF-8 chacun. La charge utile de chaque opération est limitée à 256 Kio de données JSON. Limitez chaque invocation du script à 30 secondes et à 4 Mio de sortie, opérations rejouées comprises.

Lors de la [reprise](/fr/guide/sandflow/runs), SandFlow exécute le même code à partir des résultats enregistrés. N’utilisez jamais l’horloge ni de nombres aléatoires pour choisir le prochain appel. Si la séquence diffère, l’exécution est mise en pause.
