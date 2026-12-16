#!/bin/sh
# Mutation test of the circuits of stage B (see mutants.py): every mutant must be killed except the ones listed as kept.
cd "$(dirname "$0")" && exec python3 mutants.py
