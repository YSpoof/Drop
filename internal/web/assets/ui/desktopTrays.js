// The action of the rows that only the desktop app has.

const action = "showInFolder";

const isStored = ({kind, side, state}) => kind === "file" && side === "received" && state === "done";

/**
 * Gives each finished received file the action that shows it in the file manager.
 *
 * @param {object} config
 * @param {ReturnType<typeof import("./trayModel.js").createTrayModel>} config.model of the trays,
 *   whose view asks it for the actions of a row and hands it the chosen one
 * @param {(command: {type: string, id: string}) => void} config.send
 */
export function addShowInFolder({model, send}) {
  const {actionsOf, act} = model;
  model.actionsOf = (row) => (isStored(row) ? [action, ...actionsOf(row)] : actionsOf(row));
  model.act = (side, key, chosen, onCommit) => {
    if (chosen !== action) return act(side, key, chosen, onCommit);
    send({type: action, id: model.row(side, key).id});
    return undefined;
  };
}
