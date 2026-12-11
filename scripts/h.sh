#!/bin/bash

new_directory=$(hummingbird)

if [[ "$new_directory" != "x" ]]; then
    # Change to the new directory
    cd "$new_directory"
fi

if command -v lc >/dev/null 2>&1; then
    lc
else
    clear
    ls -l
fi
