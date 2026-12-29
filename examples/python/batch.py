def step(state, input):
    next_state = state if state is not None else {"cursor": 0, "sum": 0}
    end = min(next_state["cursor"] + 100, input["limit"])
    while next_state["cursor"] < end:
        next_state["cursor"] += 1
        next_state["sum"] += next_state["cursor"]

    return {
        "state": next_state,
        "done": next_state["cursor"] == input["limit"],
        "result": next_state["sum"],
    }
