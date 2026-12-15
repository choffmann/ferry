package audit

var manualChecks = []struct {
	block Block
	title string
}{
	{Block2, "SeatsPerDeparture is changed in a commit of its own"},
	{Block3, "v0.1.1 is merged with the conflict resolved"},
	{Block3, "main is protected and pull requests are reviewed by another member"},
	{Block4, "the container delivers a boarding pass, a code change does not download dependencies again"},
	{Block4, "the table with three measured image variants is in the repository"},
	{Block6, "a push to main publishes the images and deploys, the pipeline takes a reasonable time"},
	{Block7, "a second playbook run reports changed=0, one variable adds a machine"},
	{Block8, "the PVC is Bound, a second kubectl apply reports unchanged"},
	{Block9, "the ingress answers on ferry.localhost"},
	{Block10, "README has the environment table and the decision, every environment has its own token"},
	{Block11, "both Applications are Synced and Healthy, the prod tag changed through a pull request"},
	{Block11, "README explains the Argo CD setup, DEPLOY_KEY=… just up builds the system from nothing"},
	{Submission, "statement of contributions, comparison of GitLab CI and GitHub Actions"},
}

func checkManual(*Env) []Result {
	var out []Result
	for _, m := range manualChecks {
		out = append(out, Result{Block: m.block, Status: Manual, Title: m.title})
	}
	return out
}
