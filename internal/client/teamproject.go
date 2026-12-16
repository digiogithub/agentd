package client

import "github.com/digiogithub/agentd/internal/proto"

// TeamProjects lists the remembered team projects (team "" = all).
func (c *Client) TeamProjects(teamName string) (proto.TeamProjectsResult, error) {
	var r proto.TeamProjectsResult
	err := c.Call(proto.OpTeamProjects, proto.TeamProjectsArgs{Team: teamName}, &r)
	return r, err
}

// TeamProjectSet turns the automatic join of a project directory on or off.
func (c *Client) TeamProjectSet(dir string, remember bool) (proto.TeamProject, error) {
	var r proto.TeamProject
	err := c.Call(proto.OpTeamProjectSet, proto.TeamProjectSetArgs{Dir: dir, Remember: remember}, &r)
	return r, err
}

// TeamProjectForget drops the memory of a project directory.
func (c *Client) TeamProjectForget(dir string) (proto.TeamProjectForgetResult, error) {
	var r proto.TeamProjectForgetResult
	err := c.Call(proto.OpTeamProjectForget, proto.TeamProjectForgetArgs{Dir: dir}, &r)
	return r, err
}
