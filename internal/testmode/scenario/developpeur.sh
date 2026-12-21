# Faux Développeur de l'instance de test : un commit par passage, sans quoi l'intégration s'arrêterait.
echo "ticket $NEWTON_TICKET $(date +%s%N)" >> livre.txt
git add livre.txt && git -c user.name=newton-essai -c user.email=essai@newton.invalid commit -qm "essai : ticket $NEWTON_TICKET"
