# Configurer SandCrew

Utilisez la même organisation pour l’appareil, le profil d’exécuteur et la session. SandCrew demande à SandRun une session de développement. SandRun utilise les ressources d’OwnSand sans qu’un membre ait à copier une clé API OwnSand.

## Préparer l’organisation

1. Dans la [console Delino](/fr/guide/getting-started/console), sélectionnez votre organisation personnelle ou créez une équipe. Le propriétaire accorde à chaque utilisateur l’accès à **SandCrew**. Accordez les droits d’administrateur du produit aux personnes qui gèrent les paramètres de SandCrew. Les utilisateurs de sessions n’ont pas besoin de l’autorisation de consulter la liste des appareils de l’équipe.
2. Demandez à un administrateur OwnSand de [configurer la facturation et d’ajouter un appareil](/fr/guide/ownsand/quickstart). Vérifiez que l’appareil est en ligne et dispose de ressources suffisantes pour le système invité dont vous avez besoin.
3. Dans SandRun, [créez un profil d’exécuteur](/fr/guide/sandrun/profiles) de type **Session de développement** avec un système invité Linux ou macOS et sans limite de durée de vie. Les systèmes invités Windows ne prennent pas en charge la configuration réseau requise, qui autorise uniquement les connexions sortantes. Un profil GitHub Actions ne permet pas d’exécuter une session.
4. En tant que propriétaire ou administrateur SandCrew, ouvrez les **Paramètres de l’organisation** dans SandCrew. Sous **Profils d’exécuteur autorisés**, sélectionnez le profil et enregistrez les modifications. Aucun profil n’est autorisé par défaut.

## Connecter un agent

Dans les **Paramètres**, ajoutez [votre identifiant fournisseur](/fr/guide/sandcrew/secrets) ou demandez à un administrateur SandCrew de définir un identifiant partagé dans les **Paramètres de l’organisation**. Ouvrez **Nouvelle session** et sélectionnez ce fournisseur. Vérifiez que le profil est disponible et que le formulaire ne vous demande plus d’identifiant.

Delino ne facture pas de frais d’utilisation distincts pour SandCrew. L’organisation paie les [frais d’utilisation d’OwnSand](/fr/guide/accounts-billing/prices). Pour connaître les coûts d’utilisation des modèles, consultez les conditions du compte fournisseur que vous utilisez.

## Définir les limites d’inactivité et de conservation

Dans les **Paramètres de l’organisation**, définissez le délai de mise en pause sur un nombre entier de minutes compris entre 1 et 1 440 (10 par défaut). Pour la durée de conservation des sessions en pause, choisissez un nombre entier de jours compris entre 1 et 365 (30 par défaut) ou sélectionnez **Illimitée**. Le délai commence à courir lorsque l’agent attend une intervention de votre part, et non pendant qu’il travaille.

Réduire la durée de conservation peut mettre fin plus tôt à une pause en cours. La prolonger ne reporte pas nécessairement une date de suppression déjà affichée. Consultez la liste des sessions et [enregistrez votre travail avant cette échéance](/fr/guide/sandcrew/sessions).
