"""Module entrypoint so `python -m nx_worker` runs the 24/7 worker loop."""
from .loop import main

if __name__ == "__main__":
    main()
