# fixed

A GitHub delivery that took more than two minutes to handle could undo the retry that had taken it over.

When the slow attempt failed, it removed the retry's claim, and a third copy of the delivery could then run beside the retry. When it finished, it marked the delivery as handled while the retry was still running. An attempt now touches only its own claim.
