# local/

Files for this lab only. They live on the `lab` branch and are never part of a
pull request; upstream never touches this folder, so merging upstream does not
conflict with it.

- `start.sh`: starts the simulator with this lab's flags. Data stays in `./data`.
- `lab.yaml`: this lab's scenario. Changing it makes the simulator rebuild from
  the file at the next start, dropping what was changed in the console (such as
  datacenters added there). Make such changes in the console, or add them to
  this file first.
